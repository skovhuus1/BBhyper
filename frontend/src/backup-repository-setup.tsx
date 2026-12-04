import { useState, type FormEvent } from "react";
import { api } from "./api";
import { errorText, type Translate } from "./i18n";

type ConnectionResult = { ready: boolean; probeCleaned: boolean; objectLockEnabled?: boolean; availableBytes?: number };
type RepositoryKind = "s3" | "sftp" | "webdav";

export function RepositorySetup({ path, csrf, t, onRegistered, close }: {
  path: string; csrf?: string; t: Translate; onRegistered: (id: string) => void; close: () => void;
}) {
  const [id, setId] = useState(() => crypto.randomUUID());
  const [kind, setKind] = useState<RepositoryKind>("s3");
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
    const raw = (key: string) => String(values.get(key) ?? "");
    const value = (key: string) => raw(key).trim();
    let connection: Record<string, string | number>;
    switch (kind) {
      case "s3":
        connection = { repositoryId: id, endpoint: value("endpoint"), bucket: value("bucket"), region: value("region"), prefix: value("prefix"),
          accessKey: raw("accessKey"), secretKey: raw("secretKey"), sessionToken: raw("sessionToken"), certificateAuthority: value("certificateAuthority"),
          immutableDays: Number(value("immutableDays")) };
        break;
      case "sftp":
        connection = { repositoryId: id, host: value("host"), port: Number(value("port")), user: raw("user"), remotePath: raw("remotePath"),
          hostFingerprint: value("hostFingerprint"), password: raw("password"), privateKey: raw("privateKey"), bandwidthKiBps: Number(value("bandwidthKiBps")) };
        break;
      case "webdav":
        connection = { repositoryId: id, endpoint: value("endpoint"), username: raw("username"), password: raw("password"), token: raw("token"),
          certificateAuthority: value("certificateAuthority") };
        break;
    }
    const destination = path + "/" + kind;
    setPending(register ? "register" : "test");
    setError("");
    if (!register) setTested(undefined);
    try {
      const request = register ? { ...connection, name: value("repositoryName"), recoveryIdentity: value("recoveryIdentity") } : connection;
      const result = await api<ConnectionResult>(register ? destination : destination + "/test", "POST", request, csrf);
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
      <label className="repository-setup-wide">{t("Type af backupmål", "Repository type")}
        <select name="kind" value={kind} onChange={event => {
          setKind(event.target.value as RepositoryKind);
          setId(crypto.randomUUID());
        }}>
          <option value="s3">S3 / MinIO</option>
          <option value="sftp">SFTP</option>
          <option value="webdav">WebDAV / HTTPS</option>
        </select>
      </label>
      {kind === "s3" && <S3SetupFields t={t} />}
      {kind === "sftp" && <SFTPSetupFields t={t} />}
      {kind === "webdav" && <WebDAVSetupFields t={t} />}
      {tested?.ready && <>
        <label>{t("Navn på backupmål", "Repository name")}<input name="repositoryName" required maxLength={80} /></label>
        <label>{t("Privat age-gendannelsesnøgle", "Private age recovery identity")}
          <input name="recoveryIdentity" type="password" autoComplete="off" required maxLength={1024} /></label>
        <p className="repository-setup-wide" role="status">{t("Forbindelse, læsning og skrivning er bekræftet.", "Connection, reads and writes verified.")}
          {tested.objectLockEnabled === true && <> {t("Bucketen understøtter Object Lock.", "The bucket supports Object Lock.")}</>}
          {tested.availableBytes !== undefined && <> {t("Ledig plads", "Available space")} {new Intl.NumberFormat(undefined, {
            maximumFractionDigits: 2, style: "unit", unit: "gigabyte", unitDisplay: "short",
          }).format(tested.availableBytes / 1e9)}.</>}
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

function S3SetupFields({ t }: { t: Translate }) {
  return <>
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
  </>;
}

function SFTPSetupFields({ t }: { t: Translate }) {
  const [key, setKey] = useState(false);
  return <>
    <label>{t("Værtsnavn eller IP", "Hostname or IP")}<input name="host" required maxLength={253} /></label>
    <label>{t("Port", "Port")}<input name="port" type="number" min={1} max={65535} step={1} defaultValue={22} required /></label>
    <label>{t("SFTP-brugernavn", "SFTP username")}<input name="user" required maxLength={255} autoComplete="off" /></label>
    <label>{t("Mappe på serveren", "Remote directory")}<input name="remotePath" required maxLength={2048} placeholder="/backup/bbhyper" /></label>
    <label>{t("Serverens SSH-fingeraftryk", "Server SSH fingerprint")}
      <input name="hostFingerprint" required maxLength={64} placeholder="SHA256:…" /></label>
    <label>{t("Båndbredde i KiB/s", "Bandwidth in KiB/s")}
      <input name="bandwidthKiBps" type="number" min={0} max={4294967295} step={1} defaultValue={0} />
      <small>{t("Brug 0 for ubegrænset båndbredde.", "Use 0 for unlimited bandwidth.")}</small>
    </label>
    <label>{t("Godkendelse", "Authentication")}
      <select value={key ? "key" : "password"} onChange={event => setKey(event.target.value === "key")}>
        <option value="password">{t("Adgangskode", "Password")}</option>
        <option value="key">{t("Privat SSH-nøgle", "Private SSH key")}</option>
      </select>
    </label>
    {key ? <label>{t("Privat SSH-nøgle uden passphrase", "Private SSH key without a passphrase")}
      <textarea name="privateKey" rows={3} maxLength={65536} autoComplete="off" required /></label> :
      <label>{t("SFTP-adgangskode", "SFTP password")}
        <input name="password" type="password" autoComplete="off" maxLength={4096} required /></label>}
  </>;
}

function WebDAVSetupFields({ t }: { t: Translate }) {
  const [useToken, setUseToken] = useState(false);
  return <>
    <label>{t("WebDAV-mappe (HTTPS)", "WebDAV directory (HTTPS)")}
      <input name="endpoint" type="url" required maxLength={2048} placeholder="https://backup.example.net/dav/bbhyper/" />
    </label>
    <label>{t("Godkendelse", "Authentication")}
      <select value={useToken ? "token" : "password"} onChange={event => setUseToken(event.target.value === "token")}>
        <option value="password">{t("Brugernavn og adgangskode", "Username and password")}</option>
        <option value="token">{t("Adgangstoken", "Access token")}</option>
      </select>
    </label>
    {useToken ? <label>{t("WebDAV-adgangstoken", "WebDAV access token")}
      <input name="token" type="password" autoComplete="off" required maxLength={8192} />
    </label> : <>
      <label>{t("WebDAV-brugernavn", "WebDAV username")}<input name="username" autoComplete="off" required maxLength={255} /></label>
      <label>{t("WebDAV-adgangskode", "WebDAV password")}
        <input name="password" type="password" autoComplete="off" required maxLength={4096} />
      </label>
    </>}
    <details className="repository-setup-wide"><summary>{t("Privat certifikatmyndighed", "Private certificate authority")}</summary>
      <label>{t("Certifikatmyndighed (PEM)", "Certificate authority (PEM)")}<textarea name="certificateAuthority" rows={3} maxLength={65536} /></label>
    </details>
  </>;
}
