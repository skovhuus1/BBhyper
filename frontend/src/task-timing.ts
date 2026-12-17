import type { Job } from "./api";

export const shutdownMilestones = new Set(["vm_shutdown_dispatching", "vm_shutdown_accepted", "vm_shutdown_requested"]);

export function taskTiming(job: Job, now = Date.now()) {
  const transfer = job.kind === "iso.download" || job.kind === "vm.create-with-media" ? job.progress : undefined;
  const active = job.status === "running" || job.status === "retrying" || job.status === "queued";
  let percent: number | undefined;
  if (job.status === "completed") percent = 100;
  else if (job.kind === "vm.filesystem.restore" && active && job.status !== "retrying" &&
    (job.progress?.stage === "copy" || job.progress?.stage === "verify") && job.progress.percent != null) {
    // 100% within one stage is not overall completion.
    percent = job.progress.percent;
  } else if (job.kind === "storage.zfs.scrub" && job.result?.progress != null && job.result.progress < 100) {
    percent = job.result.progress;
  } else if (transfer?.total && transfer.bytes >= 0 && transfer.bytes < transfer.total) {
    // All bytes transferred does not confirm verification or VM installation.
    percent = Math.floor(100 * transfer.bytes / transfer.total);
  }
  const end = job.finishedAt ? Date.parse(job.finishedAt) : active ? now : NaN;
  const seconds = job.startedAt ? Math.floor((end - Date.parse(job.startedAt)) / 1000) : NaN;
  const duration = seconds >= 0 ? [Math.floor(seconds / 3600), Math.floor(seconds / 60) % 60, seconds % 60]
    .map(part => String(part).padStart(2, "0")).join(":") : "—";
  return { percent, duration, pending: active && !!job.startedAt && percent == null };
}
