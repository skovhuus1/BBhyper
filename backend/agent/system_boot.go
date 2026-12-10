package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func runSystemBootCommand(ctx context.Context, command string, input any) ([]byte, string, error) {
	data, err := json.Marshal(input)
	if err != nil {
		return nil, "", err
	}
	return runSystemBootService(ctx, defaultNodeUpdateTransactions, data, "/usr/lib/bbhyper/bbhyper-release", command)
}

func runSystemBootService(ctx context.Context, stateDir string, input []byte, program string, args ...string) ([]byte, string, error) {
	return runLocalSystemService(ctx, stateDir, input, 12*time.Minute, nil, program, args...)
}

type systemServiceSandbox struct {
	writablePaths  []string
	privateTmp     bool
	cacheDirectory string
	stopOnCancel   bool
	resultLimit    int64
	hostNetwork    bool
}

func runLocalSystemService(ctx context.Context, stateDir string, input []byte, timeout time.Duration, sandbox *systemServiceSandbox, program string, args ...string) ([]byte, string, error) {
	work, err := os.MkdirTemp(stateDir, ".boot-control-")
	if err != nil {
		return nil, "", err
	}
	defer os.RemoveAll(work)
	request, result, diagnostics := filepath.Join(work, "request"), filepath.Join(work, "result"), filepath.Join(work, "error")
	for _, file := range []struct {
		path string
		data []byte
	}{{request, input}, {result, nil}, {diagnostics, nil}} {
		if err := os.WriteFile(file.path, file.data, 0600); err != nil {
			return nil, "", err
		}
	}
	// A oneshot start completes when the process exits, which lets the root agent
	// use systemd's private connection even on an offline host without D-Bus.
	dispatch := []string{"--quiet", "--collect", "--no-ask-password", "--service-type=oneshot",
		"--property=TimeoutStartSec=" + timeout.String(),
		"--property=StandardInput=file:" + request, "--property=StandardOutput=file:" + result,
		"--property=StandardError=file:" + diagnostics}
	if sandbox == nil || !sandbox.hostNetwork {
		dispatch = append(dispatch, "--property=PrivateNetwork=yes")
	}
	var unit string
	if sandbox != nil {
		dispatch = append(dispatch, "--property=ProtectHome=yes", "--property=NoNewPrivileges=yes")
		if sandbox.hostNetwork {
			// ifupdown can run root-owned hooks that write DNS and DHCP state.
			dispatch = append(dispatch, "--property=UMask=0077", "--expand-environment=no")
		} else {
			writable := append([]string{work}, sandbox.writablePaths...)
			escape := strings.NewReplacer(`\`, `\\`, `"`, `\"`)
			for i, path := range writable {
				writable[i] = `"` + escape.Replace(path) + `"`
			}
			dispatch = append(dispatch, "--property=ProtectSystem=strict",
				"--property=RestrictAddressFamilies=AF_UNIX AF_NETLINK", "--property=ReadWritePaths="+strings.Join(writable, " "))
		}
		if sandbox.privateTmp {
			dispatch = append(dispatch, "--property=PrivateTmp=yes")
		}
		if sandbox.cacheDirectory != "" {
			dispatch = append(dispatch, "--property=CacheDirectory="+sandbox.cacheDirectory, "--property=CacheDirectoryMode=0700")
		}
		if sandbox.stopOnCancel {
			unit = "bbhyper-" + strings.TrimPrefix(filepath.Base(work), ".") + ".service"
			dispatch = append(dispatch, "--unit="+unit, "--expand-environment=no", "--property=TimeoutStopSec=5s")
		}
	}
	dispatch = append(dispatch, "--", program)
	output, runErr := exec.CommandContext(ctx, "/usr/bin/systemd-run", append(dispatch, args...)...).CombinedOutput()
	if unit != "" && ctx.Err() != nil {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 8*time.Second)
		_ = exec.CommandContext(cleanup, "/usr/bin/systemctl", "stop", unit).Run()
		cancel()
	}
	stderr, logErr := readBootServiceFile(diagnostics, 1024)
	reason := strings.TrimSpace(string(stderr))
	if reason == "" && runErr != nil {
		reason = strings.TrimSpace(string(output[:min(1024, len(output))]))
	}
	if runErr != nil || logErr != nil {
		return nil, reason, errors.Join(runErr, logErr)
	}
	resultLimit := int64(8193)
	if sandbox != nil && sandbox.resultLimit > 0 {
		resultLimit = sandbox.resultLimit
	}
	body, err := readBootServiceFile(result, resultLimit)
	return body, reason, err
}

func readBootServiceFile(name string, limit int64) ([]byte, error) {
	file, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return io.ReadAll(io.LimitReader(file, limit))
}
