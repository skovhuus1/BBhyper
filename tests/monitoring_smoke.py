"""Verify a real Prometheus scrape and Grafana query against the disposable deployment."""

import base64
import json
import os
import secrets
import shutil
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.parse
import urllib.request
from pathlib import Path


PROMETHEUS = "prom/prometheus:v3.16.0"
GRAFANA = "grafana/grafana:13.3.2"
PROMETHEUS_ORIGIN = "http://127.0.0.1:19090"
GRAFANA_ORIGIN = "http://127.0.0.1:13000"
dashboard_path = Path("frontend/public/monitoring/bbhyper-grafana.json")
token_path = Path(sys.argv[1])
client = urllib.request.build_opener(urllib.request.ProxyHandler({}))


def json_request(origin, path, *, headers=None, data=None):
    headers = dict(headers or {})
    if data is not None:
        data = json.dumps(data).encode()
        headers["Content-Type"] = "application/json"
    with client.open(urllib.request.Request(origin + path, headers=headers, data=data), timeout=5) as response:
        return json.load(response)


def wait_for(probe, description, timeout=100):
    deadline = time.monotonic() + timeout
    last_error = None
    while time.monotonic() < deadline:
        try:
            answer = probe()
            if answer:
                return answer
        except (urllib.error.URLError, TimeoutError) as error:
            last_error = error
        time.sleep(2)
    raise AssertionError(f"Timed out checking {description}: {last_error}")


def run_container(name, args, image, command=(), env=None):
    subprocess.run(
        ["docker", "run", "--rm", "-d", "--name", name, "--network", "host", *args, image, *command],
        check=True, stdout=subprocess.DEVNULL, env=env,
    )


def prometheus_query(expr):
    path = "/api/v1/query?" + urllib.parse.urlencode({"query": expr})
    return json_request(PROMETHEUS_ORIGIN, path)["data"]["result"]


def scrape_is_ready():
    jobs = prometheus_query('up{job=~"bbhyper-.+"}')
    return len(jobs) == 2 and all(value["value"][1] == "1" for value in jobs)


def measured_hosts():
    points = prometheus_query('bbhyper_resource_memory_used_bytes{resource_kind="host"}')
    return points if len(points) == 2 and all(float(point["value"][1]) > 0 for point in points) else None


settings = Path(".bbhyper/compose.env").read_text(encoding="utf-8").splitlines()
origin = next(line.partition("=")[2].strip() for line in settings if line.startswith("BBHYPER_PUBLIC_ORIGIN="))
target = urllib.parse.urlsplit(origin).netloc
uid, gid = os.getuid(), os.getgid()
suffix = secrets.token_hex(4)
prom_name, grafana_name = "bbhyper-prometheus-" + suffix, "bbhyper-grafana-" + suffix
containers = []
try:
    with tempfile.TemporaryDirectory(prefix="bbhyper-monitoring-") as directory:
        work = Path(directory)
        shutil.copyfile(token_path, work / "token")
        (work / "token").chmod(0o600)
        shutil.copyfile(".bbhyper/tls.crt", work / "ca.crt")
        config = "scrape_configs:\n"
        for job, protocol in (("openmetrics", "OpenMetricsText1.0.0"), ("text", "PrometheusText0.0.4")):
            config += f"""  - job_name: bbhyper-{job}
    scheme: https
    metrics_path: /metrics
    scrape_interval: 4s
    scrape_timeout: 3s
    scrape_protocols: [{protocol}]
    authorization:
      credentials_file: /probe/token
    tls_config:
      ca_file: /probe/ca.crt
    static_configs:
      - targets: [{json.dumps(target)}]
"""
        (work / "prometheus.yml").write_text(config, encoding="utf-8")
        run_container(
            prom_name, ["--user", f"{uid}:{gid}", "--volume", f"{work}:/probe:ro",
                        "--tmpfs", f"/prometheus:uid={uid},gid={gid},mode=0700"], PROMETHEUS,
            ("--config.file=/probe/prometheus.yml", "--storage.tsdb.path=/prometheus",
             "--web.listen-address=127.0.0.1:19090"),
        )
        containers.append(prom_name)
        wait_for(scrape_is_ready, "Prometheus scrape in both formats")
        points = wait_for(measured_hosts, "real host memory measurements from both scrape protocols")
        resource_id = points[0]["metric"]["resource_id"]
        assert all(point["metric"]["resource_id"] == resource_id for point in points)
        allowed_labels = {"__name__", "host_id", "resource_id", "resource_kind", "instance", "job"}
        assert all(set(point["metric"]) == allowed_labels for point in points)

        datasources = work / "provisioning/datasources"
        dashboards = work / "provisioning/dashboards"
        provisioned = work / "dashboards"
        for path in (datasources, dashboards, provisioned):
            path.mkdir(parents=True)
        (datasources / "prometheus.yaml").write_text(f"""apiVersion: 1
datasources:
  - name: BBHyper
    type: prometheus
    uid: bbhyper-prometheus
    access: proxy
    isDefault: true
    url: {PROMETHEUS_ORIGIN}
    jsonData:
      timeInterval: 4s
""", encoding="utf-8")
        (dashboards / "bbhyper.yaml").write_text("""apiVersion: 1
providers:
  - name: BBHyper
    type: file
    options:
      path: /probe/dashboards
""", encoding="utf-8")
        shutil.copyfile(dashboard_path, provisioned / dashboard_path.name)
        password = secrets.token_hex(24)
        env = {**os.environ, "GF_SECURITY_ADMIN_PASSWORD": password}
        run_container(
            grafana_name, ["--user", f"{uid}:{gid}", "--volume", f"{work}:/probe:ro",
                           "--tmpfs", f"/var/lib/grafana:uid={uid},gid={gid},mode=0700",
                           "--env", "GF_SECURITY_ADMIN_PASSWORD", "--env", "GF_SERVER_HTTP_ADDR=127.0.0.1",
                           "--env", "GF_SERVER_HTTP_PORT=13000", "--env", "GF_PATHS_PROVISIONING=/probe/provisioning",
                           "--env", "GF_LOG_MODE=console", "--env", "GF_PLUGINS_PREINSTALL_DISABLED=true",
                           "--env", "GF_ANALYTICS_REPORTING_ENABLED=false", "--env", "GF_ANALYTICS_CHECK_FOR_UPDATES=false"],
            GRAFANA, env=env,
        )
        containers.append(grafana_name)
        login = {"Authorization": "Basic " + base64.b64encode(f"admin:{password}".encode()).decode()}
        dashboard = wait_for(
            lambda: json_request(GRAFANA_ORIGIN, "/api/dashboards/uid/bbhyper-metrics", headers=login),
            "provisioned Grafana dashboard",
        )["dashboard"]
        memory_panel = next(panel for panel in dashboard["panels"] if panel["title"] == "Brugt RAM")
        expression = memory_panel["targets"][0]["expr"]
        expression = expression.replace("${resource_kind:regex}", "host").replace("${resource_id:regex}", resource_id)
        result = json_request(GRAFANA_ORIGIN, "/api/ds/query", headers=login, data={
            "from": "now-5m",
            "to": "now",
            "queries": [{
                "refId": "A", "intervalMs": 4000, "maxDataPoints": 90, "expr": expression,
                "instant": True, "range": False, "datasource": {"type": "prometheus", "uid": "bbhyper-prometheus"},
            }],
        })["results"]["A"]
        assert result["status"] == 200 and result["frames"], "Grafana did not receive dashboard series"
        assert any(
            resource_id in json.dumps(frame["schema"]) and any(
                isinstance(value, (int, float)) and value > 0 for value in frame["data"]["values"][-1]
            )
            for frame in result["frames"]
        ), "Grafana did not receive a positive RAM sample for the selected BBHyper resource"
        print("BBHYPER_PROMETHEUS_GRAFANA_OK")
except Exception:
    for container in containers:
        subprocess.run(["docker", "logs", "--tail", "40", container], check=False)
    raise
finally:
    for container in reversed(containers):
        subprocess.run(["docker", "stop", container], check=False, stdout=subprocess.DEVNULL)
    token_path.unlink(missing_ok=True)
