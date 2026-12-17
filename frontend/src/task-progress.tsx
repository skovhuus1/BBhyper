import { useEffect, useState } from "react";
import type { Job } from "./api";
import type { Translate } from "./i18n";
import { taskTiming } from "./task-timing";

const stages = {
  prepare: ["Kontrollerer kilde og opsætning", "Checking source and configuration"],
  stage: ["Klargør disken", "Preparing the disk"],
  copy: ["Kopierer disken", "Copying the disk"],
  verify: ["Sammenligner diskene", "Comparing disks"],
  publish: ["Registrerer ny VM", "Registering new VM"],
} as const;

export function outstanding(status: string) {
  return ["queued", "running", "retrying"].includes(status);
}

export function TaskDuration({ job }: { job: Job }) {
  const [, tick] = useState(0);
  const running = outstanding(job.status) && !!job.startedAt && !job.finishedAt;
  useEffect(() => {
    if (!running) return;
    const timer = setInterval(() => tick(v => v + 1), 1000);
    return () => clearInterval(timer);
  }, [running]);
  return <span className="task-duration">{taskTiming(job).duration}</span>;
}

export function TaskProgress({ job, t, expanded }: { job: Job; t: Translate; expanded?: boolean }) {
  const { percent } = taskTiming(job);
  const active = outstanding(job.status);
  const stage = job.kind === "vm.filesystem.restore" && job.progress?.stage;
  const transfer = (job.kind === "iso.download" || job.kind === "vm.create-with-media") && job.progress;
  const inplace = job.kind === "vm.filesystem.restore" && job.request.replaceOperationId;
  const phase = inplace && stage === "publish" ? ["Opdaterer VM’en","Updating VM"] :
    inplace && stage === "verify" ? ["Anvender og kontrollerer snapshot","Applying and checking snapshot"] : stage && stages[stage];
  const label = !active ? "" : job.status === "retrying" ? t("Venter på nyt forsøg", "Waiting to retry")
    : !job.startedAt && job.status === "queued" ? t("Venter på start", "Waiting to start")
    : phase ? t(phase[0],phase[1])
    : job.kind === "vm.filesystem.restore" ? t("Afventer værtsmåling", "Waiting for host measurement")
    : transfer && transfer.total && transfer.bytes === transfer.total ? t("Afventer afslutning", "Waiting for completion")
    : transfer ? Math.floor(transfer.bytes / 1048576) + " MiB" + (transfer.bytesPerSecond ? " · " + (transfer.bytesPerSecond / 1048576).toFixed(1) + " MiB/s" : "")
    : job.kind === "storage.zfs.scrub" && job.result?.state === "paused" ? t("På pause", "Paused")
    : percent == null ? t("Ingen måling endnu", "No measurement yet") : "";
  if (!active && percent == null) return <>—</>;
  const moving = !!job.startedAt && active && job.status !== "retrying" && !(job.kind === "storage.zfs.scrub" && job.result?.state === "paused");
  return <div className="task-meter" data-wide={expanded}>
    {label && <small>{label}</small>}
    {(percent != null || moving) && <span className="job-table-progress">
      <progress aria-label={phase && active ? label : t("Fremdrift", "Progress")} value={percent} max={100}/>
      {percent != null && <span>{percent} %</span>}
    </span>}
    {expanded && active && stage && <small>{t("Procenten gælder det aktuelle trin. Opgaven afsluttes, når værten bekræfter gendannelsen.", "Percentages refer to the current step. The job completes when the host confirms the restore.")}</small>}
  </div>;
}
