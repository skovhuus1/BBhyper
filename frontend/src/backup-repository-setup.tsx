import { useState, type FormEvent } from "react";
import { api } from "./api";
import { errorText, type Translate } from "./i18n";

type ConnectionResult = { ready: boolean; probeCleaned: boolean; objectLockEnabled?: boolean };

export function S3RepositorySetup({ path, csrf, t, onRegistered, close }: {
  path: string; csrf?: string; t: Translate; onRegistered: (id: string) => void; close: () => void;
}) {
  const [id] = useState(() => crypto.randomUUID());
  const [tested, setTested] = useState<ConnectionResult>();
  const [pending, setPending] = useState<"test" | "register">();
  const [error, setError] = useState("");

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (pending) return;
    const submitter = (event.nativeEvent as SubmitEvent).submitter;
    const register = submitter instanceof HTMLButtonElement && submitter.value === "register";
    if (register && !tested?.ready) return;
    const form = event.currentTarget;
    const values = new FormData(form);
    const value = (key: string) => String(values.get(key) ?? "").trim();
    const connection = { repositoryId: id, endpoint: value("endpoint"), bucket: value("bucket"), region: value("region"),
      prefix: value("prefix"), accessKey: value("accessKey"), secretKey: value("secretKey"), sessionToken: value("sessionToken"),
      certificateAuthority: value("certificateAuthority"), immutableDays: Number(value("immutableDays")) };
    setPending(register ? "register" : "test");
    setError("");
    if (!register) setTested(undefined);
    try {
      const request = register ? { ...connection, name: value("repositoryName"), recoveryIdentity: value("recoveryIdentity") } : connection;
      const result = await api<ConnectionResult>(register ? path : path + "/test", "POST", request, csrf);
      if (register) {
        form.reset();
        onRegistered(id);
      } else {
        setTested(result);
      }
    } catch (failure) {
      setError(errorText(failure, t));
    } finally {
      setPending(undefined);
    }
  }

  return <form className="repository-setup" onSubmit={submit} onChange={event => {
    setError("");
    const name = (event.target as HTMLInputElement | HTMLTextAreaElement).name;
    if (name !== "recoveryIdentity" && name !== "repositoryName") setTested(undefined);
  }}>
    <fieldset className="repository-setup-grid" disabled={!!pending}>
      <label>{t("Endpoint (HTTPS)", "Endpoint (HTTPS)")}<input name="endpoint" type="url" required maxLength={1024} placeholder="https://s3.example.net" /></label>
      <label>Bucket<input name="bucket" required maxLength={63} /></label>
      <label>{t("Region", "Region")}<input name="region" required maxLength={63} defaultValue="us-east-1" /></label>
      <label>{t("Præfiks", "Prefix")}<input name="prefix" maxLength={512} /></label>
      <label>{t("Adgangsnøgle", "Access key")}<input name="accessKey" type="password" autoComplete="off" required maxLength={128} /></label>
      <label>{t("Hemmelig nøgle", "Secret key")}<input name="secretKey" type="password" autoComplete="off" required maxLength={512} /></label>
      <label>{t("Object Lock i dage", "Object Lock in days")}
        <input name="immutableDays" type="number" min={0} max={3650} step={1} defaultValue={0} />
        <small>{t("En værdi over 0 kræver COMPLIANCE-lås for hver kopi.", "A value above 0 requires a COMPLIANCE lock for each copy.")}</small>
      </label>
      <details className="repository-setup-wide"><summary>{t("Privat certifikat eller midlertidigt token", "Private certificate or temporary token")}</summary>
        <label>{t("Certifikatmyndighed (PEM)", "Certificate authority (PEM)")}<textarea name="certificateAuthority" rows={3} maxLength={65536} /></label>
        <label>{t("Sessionstoken", "Session token")}<input name="sessionToken" type="password" autoComplete="off" maxLength={8192} /></label>
      </details>
      {tested?.ready && <>
        <label>{t("Navn på backupmål", "Repository name")}<input name="repositoryName" required maxLength={80} /></label>
        <label>{t("Privat age-gendannelsesnøgle", "Private age recovery identity")}
          <input name="recoveryIdentity" type="password" autoComplete="off" required maxLength={1024} /></label>
        <p className="repository-setup-wide" role="status">{t("Forbindelse, læsning og skrivning er bekræftet.", "Connection, reads and writes verified.")}
          {tested.objectLockEnabled === true && <> {t("Bucketen understøtter Object Lock.", "The bucket supports Object Lock.")}</>}
          {!tested.probeCleaned && <> {t("Værten kunne ikke fjerne testobjektet.", "The host could not remove the test object.")}</>}
        </p>
      </>}
    </fieldset>
    {error && <p className="error" role="alert">{error}</p>}
    <div className="actions">
      <button type="submit" value="test" className={tested?.ready ? "secondary" : undefined} disabled={!!pending} formNoValidate={tested?.ready}>
        {pending === "test" ? t("Tester…", "Testing…") : t("Test forbindelse", "Test connection")}
      </button>
      {tested?.ready && <button type="submit" value="register" disabled={!!pending}>
        {pending === "register" ? t("Registrerer…", "Registering…") : t("Registrér backupmål", "Register repository")}
      </button>}
      <button type="button" className="secondary" disabled={!!pending} onClick={close}>{t("Annullér", "Cancel")}</button>
    </div>
  </form>;
}
