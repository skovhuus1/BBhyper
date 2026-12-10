import type { ReplicaExerciseResult } from "./api";
import type { Translate } from "./i18n";

export function ReplicaExerciseReport({ result, t }: { result: ReplicaExerciseResult; t: Translate }) {
  const report = result.report;
  const measured = (seconds: number | undefined) => seconds === undefined ? t("Ikke målt", "Not measured") : seconds + " s";
  const check = (value: boolean) => value ? t("Bekræftet", "Verified") : t("Ikke bekræftet", "Unverified");
  return <dl className="properties">
    <dt>{t("Målt RPO", "Measured RPO")}</dt><dd>{measured(result.actualRpoSeconds)}</dd>
    <dt>{t("Målt RTO", "Measured RTO")}</dt><dd>{measured(result.actualRtoSeconds)}</dd>
    {report && <>
      <dt>{t("Diskintegritet", "Disk integrity")}</dt><dd>{check(report.integrityVerified)}</dd>
      <dt>{t("Gæsteopstart", "Guest boot")}</dt><dd>{check(report.bootVerified && report.guestAgentVerified)}</dd>
      <dt>{t("Helbredstjek", "Health check")}</dt><dd>{report.applicationHealthStatus === "passed" ? t("Bestået", "Passed") :
        report.applicationHealthStatus === "failed" ? t("Fejlet", "Failed") : t("Ikke kørt", "Not run")}</dd>
      <dt>{t("Oprydning", "Cleanup")}</dt><dd>{check(report.cleanupCompleted)}</dd>
    </>}
  </dl>;
}
