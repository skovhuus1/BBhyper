import { useEffect, useId, useRef, useState, type FormEvent } from "react";
import { api, RequestError } from "./api";
import { errorText, type Translate } from "./i18n";

type ConnectionResult = {
  ready: boolean; probeCleaned: boolean; objectLockEnabled?: boolean; availableBytes?: number;
  hostFingerprint?: string; hostKeyAlgorithm?: string;
};
export type RemoteBackupKind = "s3" | "sftp" | "nfs" | "smb" | "webdav" | "ftps" | "rsync" | "bbhyper";
type RepositoryKind = RemoteBackupKind | "local" | "external";
type ExistingRepository = { id: string; kind: RemoteBackupKind };
const repositoryIDPattern = "[0-9a-fA-F]{8}(?:-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}";
const validRepositoryID = new RegExp("^" + repositoryIDPattern + "$");
type LocalBackupStorage = { id: string; name: string; capacityBytes: number; freeBytes: number; externalDrive?: boolean };

export function RepositorySetup({ path, csrf, t, onRegistered, close, existing }: {
  path: string; csrf?: string; t: Translate; onRegistered: (id: string) => void; close: () => void;
  existing?: ExistingRepository;
}) {
  const [id, setId] = useState(() => crypto.randomUUID());
  const [kind, setKind] = useState<RepositoryKind>(existing?.kind ?? "s3");
  const [tested, setTested] = useState<ConnectionResult>();
  const [pending, setPending] = useState<"test" | "register">();
  const [error, setError] = useState("");
  const [useExistingID, setUseExistingID] = useState(false);
  const [hostKey, setHostKey] = useState<{ fingerprint: string; algorithm?: string; host: string; port: number }>();
  const existingFieldID = useId();
  const confirmKey = useRef<HTMLButtonElement>(null);
  const isLocalStorage = kind === "local" || kind === "external";
  const isSSH = kind === "sftp" || kind === "rsync";
  const fields = useRef<HTMLFieldSetElement>(null);
  const existingID = existing?.id;

  useEffect(() => {
    if (existingID) fields.current?.querySelector<HTMLInputElement>("input")?.focus();
  }, [existingID]);

  useEffect(() => {
    if (hostKey && !pending && !tested) confirmKey.current?.focus();
  }, [hostKey, pending, tested]);

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (pending) return;
    const submitter = (event.nativeEvent as SubmitEvent).submitter;
    const register = submitter instanceof HTMLButtonElement && submitter.value === "register";
    const approveKey = submitter instanceof HTMLButtonElement && submitter.value === "approve-key";
    if (register && !tested?.ready) return;
    const form = event.currentTarget;
    const values = new FormData(form);
    const raw = (key: string) => String(values.get(key) ?? "");
    const value = (key: string) => raw(key).trim();
    const sshHost = value("host");
    const sshPort = Number(value("port"));
    const matchingKey = hostKey?.host === sshHost && hostKey.port === sshPort ? hostKey : undefined;
    const probe = isSSH && !register && !approveKey && !tested?.ready;
    let connection: Record<string, string | number | boolean>;
    let repositoryID = existingID ?? (value("repositoryId").toLowerCase() || id);
    if (!validRepositoryID.test(repositoryID)) {
      setError(t("Angiv et gyldigt backupmål-id.", "Enter a valid backup repository ID."));
      return;
    }
    switch (kind) {
      case "s3":
        connection = { repositoryId: repositoryID, endpoint: value("endpoint"), bucket: value("bucket"), region: value("region"), prefix: value("prefix"),
          accessKey: raw("accessKey"), secretKey: raw("secretKey"), sessionToken: raw("sessionToken"), certificateAuthority: value("certificateAuthority"),
          immutableDays: Number(value("immutableDays")) };
        break;
      case "sftp":
      case "rsync":
        if (!probe && !matchingKey) return;
        connection = probe ? { host: sshHost, port: sshPort, probeHostKey: true } :
          { repositoryId: repositoryID, host: sshHost, port: sshPort, user: raw("user"), remotePath: raw("remotePath"),
            hostFingerprint: matchingKey!.fingerprint, password: raw("password"), privateKey: raw("privateKey"), bandwidthKiBps: Number(value("bandwidthKiBps")) };
        break;
      case "nfs":
        connection = { repositoryId: repositoryID, host: value("host"), export: raw("export"), version: value("version"), security: value("security") };
        break;
      case "smb":
        connection = { repositoryId: repositoryID, host: value("host"), share: raw("share"), domain: raw("domain"), user: raw("user"), password: raw("password"),
          subdirectory: raw("subdirectory"), version: value("version"), allowUnencryptedTransport: !values.has("transportEncryption") };
        break;
      case "local":
      case "external":
        connection = { repositoryId: repositoryID, storageId: value("storageId"), directory: raw("directory"), maximumBytes: Number(value("maximumGiB")) * 1024 ** 3,
          ...(kind === "external" && { externalDrive: true }) };
        break;
      case "webdav":
        connection = { repositoryId: repositoryID, endpoint: value("endpoint"), username: raw("username"), password: raw("password"), token: raw("token"),
          certificateAuthority: value("certificateAuthority") };
        break;
      case "bbhyper": {
        const endpoint = value("endpoint");
        const match = /^https:\/\/[^/]+\/v1\/repositories\/([a-f0-9]{8}(?:-[a-f0-9]{4}){3}-[a-f0-9]{12})\/?$/.exec(endpoint);
        if (!match) {
          setError(t("Indsæt hele HTTPS-adressen fra BBHyper-backupnoden.", "Paste the complete HTTPS address from the BBHyper backup node."));
          return;
        }
        if (existing && match[1] !== existing.id) {
          setError(t("HTTPS-adressen skal pege på det valgte backupmål.", "The HTTPS address must point to the selected repository."));
          return;
        }
        repositoryID = match[1];
        connection = { repositoryId: repositoryID, endpoint, native: true, token: raw("token"), certificateAuthority: value("certificateAuthority") };
        break;
      }
      case "ftps":
        connection = { repositoryId: repositoryID, host: value("host"), port: Number(value("port")), mode: value("mode"),
          directory: raw("directory"), username: raw("username"), password: raw("password"), certificateAuthority: value("certificateAuthority") };
        break;
    }
    const destination = path + "/" + (isLocalStorage ? "local" : kind === "bbhyper" ? "webdav" : kind);
    setPending(register ? "register" : "test");
    setError("");
    if (!register) setTested(undefined);
    try {
      const request = register ? { ...connection, name: value("repositoryName"),
        ...(!isLocalStorage && { recoveryIdentity: value("recoveryIdentity") }) } : connection;
      const result = await api<ConnectionResult>(register ? destination : destination + "/test", "POST", request, csrf);
      if (register) {
        form.reset();
        onRegistered(repositoryID);
      } else if (probe) {
        if (!result.hostFingerprint) {
          setError(t("Værten returnerede intet SSH-fingeraftryk. Kontrollér, at den er opdateret.", "The host returned no SSH fingerprint. Check that it is up to date."));
          return;
        }
        setHostKey({ fingerprint: result.hostFingerprint, algorithm: result.hostKeyAlgorithm, host: sshHost, port: sshPort });
      } else {
        setTested(result);
      }
    } catch (failure) {
      const nativeConnectionFailure = kind === "bbhyper" && failure instanceof RequestError &&
        ["backup_webdav_capabilities", "backup_webdav_connection_failed", "invalid_backup_webdav_connection"].includes(failure.code);
      setError(nativeConnectionFailure ? t("Værten kunne ikke bekræfte adgang til eksporten. Kontrollér adresse, TLS-certifikat og token.",
        "The host could not verify access to the export. Check the address, TLS certificate and token.") : errorText(failure, t));
    } finally {
      setPending(undefined);
    }
  }

  return <form className="repository-setup" onSubmit={submit} onChange={event => {
    setError("");
    const name = (event.target as HTMLInputElement | HTMLTextAreaElement).name;
    if (name !== "recoveryIdentity" && name !== "repositoryName") setTested(undefined);
    if (name === "kind" || name === "host" || name === "port") setHostKey(undefined);
  }}>
    <fieldset ref={fields} className="repository-setup-grid" disabled={!!pending}>
      {existing && <p className="repository-setup-wide field-note">
        {t("Brug samme backupplacering og gendannelsesnøgle på destinationsværten.",
          "Use the same backup location and recovery identity on the destination host.")}
      </p>}
      {!existing && <label className="repository-setup-wide">{t("Type af backupmål", "Repository type")}
        <select name="kind" value={kind} onChange={event => {
          setKind(event.target.value as RepositoryKind);
          setUseExistingID(false);
          setId(crypto.randomUUID());
        }}>
          <option value="s3">S3 / MinIO</option>
          <option value="bbhyper">{t("BBHyper-backupnode", "BBHyper backup node")}</option>
          <option value="sftp">SFTP</option>
          <option value="rsync">Rsync / SSH</option>
          <option value="nfs">NFS</option>
          <option value="smb">SMB / Samba</option>
          <option value="local">{t("Lokalt lager", "Local storage")}</option>
          <option value="external">{t("Eksternt USB-drev", "External USB drive")}</option>
          <option value="webdav">WebDAV / HTTPS</option>
          <option value="ftps">FTPS</option>
        </select>
      </label>}
      {!existing && !isLocalStorage && kind !== "bbhyper" && <div className="repository-setup-wide">
        <button type="button" className="secondary" aria-expanded={useExistingID} aria-controls={existingFieldID}
          onClick={() => { setUseExistingID(value => !value); setTested(undefined); }}>
          {useExistingID ? t("Opret med et nyt id", "Create with a new ID") : t("Tilknyt med backupmål-id", "Connect by repository ID")}
        </button>
        <div id={existingFieldID} hidden={!useExistingID}>
          {useExistingID && <label>{t("Backupmålets id", "Backup repository ID")}
            <input name="repositoryId" pattern={repositoryIDPattern} maxLength={36} autoComplete="off" required />
            <small>{t("Indsæt id’et fra den vært, hvor målet allerede er registreret.", "Paste the ID from the host where the repository is already registered.")}</small>
          </label>}
        </div>
      </div>}
      {kind === "s3" && <S3SetupFields t={t} />}
      {(kind === "sftp" || kind === "rsync") && <SSHBackupSetupFields key={kind} t={t} rsync={kind === "rsync"} />}
      {kind === "nfs" && <NFSSetupFields t={t} />}
      {kind === "smb" && <SMBSetupFields t={t} />}
      {isLocalStorage && <LocalSetupFields key={kind} path={path} t={t} external={kind === "external"} invalidate={() => setTested(undefined)} />}
      {kind === "webdav" && <WebDAVSetupFields t={t} />}
      {kind === "bbhyper" && <NativeRepositoryFields t={t} />}
      {kind === "ftps" && <FTPSSetupFields t={t} />}
      {isSSH && hostKey && !tested?.ready && <div className="repository-setup-wide">
        <p>{t("Serverens SSH-fingeraftryk", "Server SSH fingerprint")} · {hostKey.host}:{hostKey.port}</p>
        <p><code>{hostKey.fingerprint}</code>{hostKey.algorithm && <> · {hostKey.algorithm}</>}</p>
        <p className="field-note">{t("Sammenlign med fingeraftrykket på backupserveren, før du godkender forbindelsen.",
          "Compare with the fingerprint on the backup server before approving the connection.")}</p>
      </div>}
      {tested?.ready && <>
        <label>{t("Navn på backupmål", "Repository name")}<input name="repositoryName" required maxLength={80} /></label>
        {!isLocalStorage && <label>{t("Privat age-gendannelsesnøgle", "Private age recovery identity")}
          <input name="recoveryIdentity" type="password" autoComplete="off" required maxLength={1024} /></label>}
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
      {isSSH && hostKey && !tested?.ready ? <>
        <button ref={confirmKey} type="submit" value="approve-key" disabled={!!pending}>
          {pending === "test" ? t("Tester…", "Testing…") : t("Godkend fingeraftryk og test", "Approve fingerprint and test")}
        </button>
        <button type="button" className="secondary" disabled={!!pending} onClick={() => { setHostKey(undefined); setError(""); }}>
          {t("Hent fingeraftryk igen", "Fetch fingerprint again")}
        </button>
      </> : <button type="submit" value="test" className={tested?.ready ? "secondary" : undefined} disabled={!!pending} formNoValidate={tested?.ready}>
        {pending === "test" ? t("Tester…", "Testing…") : t("Test forbindelse", "Test connection")}
      </button>}
      {tested?.ready && <button type="submit" value="register" disabled={!!pending}>
        {pending === "register" ? t("Registrerer…", "Registering…") : t("Registrér backupmål", "Register repository")}
      </button>}
      <button type="button" className="secondary" disabled={!!pending} onClick={close}>{t("Annullér", "Cancel")}</button>
    </div>
  </form>;
}

function LocalSetupFields({ path, t, external, invalidate }: { path: string; t: Translate; external: boolean; invalidate: () => void }) {
  const [choices, setChoices] = useState<LocalBackupStorage[]>();
  const [failure, setFailure] = useState<unknown>();
  const [revision, setRevision] = useState(0);
  useEffect(() => {
    let current = true;
    setChoices(undefined);
    setFailure(undefined);
    api<LocalBackupStorage[]>(path + "/local/storage").then(result => {
      if (current) setChoices(result.filter(item => Boolean(item.externalDrive) === external));
    }).catch(error => {
      if (current) setFailure(error);
    });
    return () => { current = false; };
  }, [path, external, revision]);
  return <>
    <label>{external ? t("USB-drev på værten", "USB drive on the host") : t("Lager på værten", "Storage on the host")}
      <select name="storageId" required defaultValue="">
        <option value="">{choices === undefined && !failure ? t("Finder lager…", "Finding storage…") : t("Vælg lager", "Choose storage")}</option>
        {choices?.map(choice => <option value={choice.id} key={choice.id}>{choice.name}</option>)}
      </select>
    </label>
    {failure != null && <p className="error repository-setup-wide" role="alert">{errorText(failure, t)}</p>}
    {external && <div>
      <button type="button" className="secondary" onClick={() => { invalidate(); setRevision(value => value + 1); }}>
        {t("Opdatér drevlisten", "Refresh drives")}
      </button>
    </div>}
    {choices?.length === 0 && <p className="repository-setup-wide" role="status">{external
      ? t("Tilslut et USB-drev med ext4 eller XFS, og montér det under /mnt/bbhyper-backup-volumes på værten.", "Connect an ext4 or XFS USB drive and mount it under /mnt/bbhyper-backup-volumes on the host.")
      : t("Værten har intet lokalt lager til backup.", "The host has no local backup storage.")}</p>}
    <label>{t("Mappe på lageret", "Directory on storage")}<input name="directory" required maxLength={1024} placeholder="backup/virtuel" /></label>
    <label>{t("Maksimal backupkapacitet (GiB)", "Maximum backup capacity (GiB)")}
      <input name="maximumGiB" type="number" min={0} max={262144} step={1} placeholder="0" />
      <small>{t("Brug 0 for at anvende lagerets ledige plads.", "Use 0 to use the available storage space.")}</small>
    </label>
  </>;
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

function SSHBackupSetupFields({ t, rsync }: { t: Translate; rsync: boolean }) {
  const [key, setKey] = useState(false);
  return <>
    <label>{t("Værtsnavn eller IP", "Hostname or IP")}<input name="host" required maxLength={253} /></label>
    <label>{t("Port", "Port")}<input name="port" type="number" min={1} max={65535} step={1} defaultValue={22} required /></label>
    <label>{rsync ? t("SSH-brugernavn", "SSH username") : t("SFTP-brugernavn", "SFTP username")}
      <input name="user" required maxLength={255} autoComplete="off" /></label>
    <label>{t("Mappe på serveren", "Remote directory")}<input name="remotePath" required maxLength={2048} placeholder="/backup/bbhyper" /></label>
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
      <label>{rsync ? t("SSH-adgangskode", "SSH password") : t("SFTP-adgangskode", "SFTP password")}
        <input name="password" type="password" autoComplete="off" maxLength={4096} required /></label>}
  </>;
}

function NFSSetupFields({ t }: { t: Translate }) {
  return <>
    <label>{t("Værtsnavn eller IP", "Hostname or IP")}<input name="host" required maxLength={253} /></label>
    <label>{t("Eksportsti", "Export path")}<input name="export" required maxLength={2048} placeholder="/backup/bbhyper" /></label>
    <label>{t("NFS-version", "NFS version")}
      <select name="version" defaultValue="4.2"><option value="4.2">4.2</option><option value="4.1">4.1</option></select>
    </label>
    <label>{t("NFS-godkendelse", "NFS authentication")}
      <select name="security" defaultValue="sys">
        <option value="sys">{t("System (UID/GID)", "System (UID/GID)")}</option>
        <option value="krb5">Kerberos</option>
        <option value="krb5i">{t("Kerberos med integritet", "Kerberos with integrity")}</option>
        <option value="krb5p">{t("Kerberos med kryptering", "Kerberos with encryption")}</option>
      </select>
      <small>{t("Kerberos kræver, at værten er konfigureret til det på forhånd.", "Kerberos requires prior host configuration.")}</small>
    </label>
  </>;
}

function SMBSetupFields({ t }: { t: Translate }) {
  return <>
    <label>{t("Værtsnavn eller IP", "Hostname or IP")}<input name="host" required maxLength={253} /></label>
    <label>{t("Sharenavn", "Share name")}<input name="share" required maxLength={255} /></label>
    <label>{t("Domæne eller arbejdsgruppe", "Domain or workgroup")}<input name="domain" maxLength={255} /></label>
    <label>{t("SMB-brugernavn", "SMB username")}<input name="user" required maxLength={255} autoComplete="off" /></label>
    <label>{t("SMB-adgangskode", "SMB password")}
      <input name="password" type="password" required maxLength={512} autoComplete="off" />
    </label>
    <label>{t("Undermappe", "Subdirectory")}<input name="subdirectory" maxLength={2048} placeholder="backup/bbhyper" /></label>
    <label>{t("SMB-version", "SMB version")}
      <select name="version" defaultValue="3.1.1">
        <option value="3.1.1">3.1.1</option><option value="3.02">3.02</option><option value="3.0">3.0</option>
      </select>
    </label>
    <label className="repository-setup-checkbox"><input name="transportEncryption" type="checkbox" defaultChecked />
      {t("Kræv krypteret SMB-forbindelse", "Require an encrypted SMB connection")}
    </label>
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

function NativeRepositoryFields({ t }: { t: Translate }) {
  return <>
    <label className="repository-setup-wide">{t("Eksportens HTTPS-adresse", "Export HTTPS address")}
      <input name="endpoint" type="url" required maxLength={2048} autoComplete="off" />
    </label>
    <label>{t("Eksportens adgangstoken", "Export access token")}
      <input name="token" type="password" autoComplete="off" required minLength={43} maxLength={43} />
    </label>
    <label>{t("Backupnodens TLS-certifikat (PEM)", "Backup node TLS certificate (PEM)")}
      <textarea name="certificateAuthority" rows={3} required maxLength={65536} />
    </label>
  </>;
}

function FTPSSetupFields({ t }: { t: Translate }) {
  const [mode, setMode] = useState("explicit");
  const [port, setPort] = useState("21");
  return <>
    <label>{t("Værtsnavn eller IP", "Hostname or IP")}<input name="host" required maxLength={253} /></label>
    <label>{t("TLS-forbindelse", "TLS connection")}
      <select name="mode" value={mode} onChange={event => {
        const next = event.target.value;
        if (port === (mode === "explicit" ? "21" : "990")) setPort(next === "explicit" ? "21" : "990");
        setMode(next);
      }}>
        <option value="explicit">{t("Eksplicit TLS", "Explicit TLS")}</option>
        <option value="implicit">{t("Implicit TLS", "Implicit TLS")}</option>
      </select>
    </label>
    <label>{t("Port", "Port")}<input name="port" type="number" required min={1} max={65535}
      value={port} onChange={event => setPort(event.target.value)} /></label>
    <label>{t("FTPS-mappe", "FTPS directory")}<input name="directory" required maxLength={2048} placeholder="/backup/bbhyper" /></label>
    <label>{t("FTPS-brugernavn", "FTPS username")}<input name="username" required maxLength={255} autoComplete="off" /></label>
    <label>{t("FTPS-adgangskode", "FTPS password")}
      <input name="password" type="password" required maxLength={4096} autoComplete="off" /></label>
    <details className="repository-setup-wide"><summary>{t("Privat certifikatmyndighed", "Private certificate authority")}</summary>
      <label>{t("Certifikatmyndighed (PEM)", "Certificate authority (PEM)")}<textarea name="certificateAuthority" rows={3} maxLength={65536} /></label>
    </details>
  </>;
}
