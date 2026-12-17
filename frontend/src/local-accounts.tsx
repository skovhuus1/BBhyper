import { StudioExplorer } from "./studio-explorer";
import { TemplateAdmin } from "./self-service";
import type { Host } from "./api";
import { InventoryAccess } from "./inventory-access";
import { useEffect, useState, type FormEvent } from "react";
import { api } from "./api";
import { errorText, type Language, type Translate } from "./i18n";
import { PageSummary } from "./page-summary";

type Account = { directory?: boolean; id: string; username?: string; email?: string; roles: string[]; active: boolean; lastLogin?: string };
type Role = { id: string; name: string; permissions: string[]; custom?: boolean; revision?: number };
type Directory = { accounts: Account[]; roles: Role[]; total: number; assignablePermissions?: string[] };

const pageSize = 25;
const directoryPath = "/identity/users";
const rolesPath = "/identity/roles";

export default function Accounts({ hosts, self, permissions: actorPermissions, csrf, language, t }: {
  hosts: Host[]; self?: string; permissions: string[]; csrf?: string; language: Language; t: Translate;
}) {
  const [view, setView] = useState<"users" | "roles">("users");
  const [search, setSearch] = useState("");
  const [offset, setOffset] = useState(0);
  const [revision, setRevision] = useState(0);
  const [reading, setReading] = useState<{ search: string; offset: number; directory: Directory }>();
  const [readError, setReadError] = useState<unknown>(null);
  const [mutationError, setMutationError] = useState<unknown>(null);
  const [notice, setNotice] = useState("");
  const [busy, setBusy] = useState(false);
  const [selectedID, setSelectedID] = useState("");
  const [selectedRoleID, setSelectedRoleID] = useState("");
  const [create, setCreate] = useState(false);
  const [editRole, setEditRole] = useState(false);
  const [confirmDisable, setConfirmDisable] = useState(false);
  const [roleEditor, setRoleEditor] = useState<Role>();
  const [confirmDeleteRole, setConfirmDeleteRole] = useState(false);
  const canManage = actorPermissions.includes("users.manage");
  const canManageRoles = actorPermissions.includes("roles.manage") && Boolean(csrf);
  const query = search.trim();
  const data = reading?.search === query && reading.offset === offset ? reading.directory : undefined;
  const roles = reading?.directory.roles ?? [];
  const selected = data?.accounts.find(account => account.id === selectedID);
  const selectedRole = roles.find(role => role.id === selectedRoleID) ?? roles[0];
  const canEdit = canManage && !!csrf && selected && self !== selected.id && !selected.directory;
  const assignableRoles = roles.filter(role => role.permissions.every(permission => actorPermissions.includes(permission)));
  const date = new Intl.DateTimeFormat(language === "da" ? "da-DK" : "en-GB", { dateStyle: "medium", timeStyle: "short" });

  useEffect(() => {
    const controller = new AbortController();
    const timer = window.setTimeout(async () => {
      try {
        const params = new URLSearchParams({ search: query, offset: String(offset) });
        const directory = await api<Directory>(directoryPath + "?" + params, "GET", undefined, undefined, {signal: controller.signal});
        if (!controller.signal.aborted) {
          setReading({ search: query, offset, directory });
          setReadError(null);
        }
      } catch (error) {
        if (!controller.signal.aborted) setReadError(error);
      }
    }, query ? 220 : 0);
    return () => { controller.abort(); window.clearTimeout(timer); };
  }, [query, offset, revision]);

  function selectAccount(id: string) {
    setSelectedID(id);
    setEditRole(false);
    setConfirmDisable(false);
    setMutationError(null);
  }

  async function mutate<T>(method: "POST" | "PATCH" | "DELETE", path: string, input: object, message: string,
    onSuccess: (result: T) => void, allowed = canManage) {
    if (!csrf || !allowed || busy) return;
    setBusy(true);
    setMutationError(null);
    setNotice("");
    try {
      onSuccess(await api<T>(path, method, input, csrf));
      setRevision(value => value + 1);
      setNotice(message);
    } catch (error) {
      setMutationError(error);
    } finally { setBusy(false); }
  }

  function openRoleEditor(role: Role = {id: "", name: "", permissions: []}) {
    setRoleEditor(role);
    setConfirmDeleteRole(false);
    setMutationError(null);
    setNotice("");
  }

  function saveCustomRole(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!roleEditor) return;
    const form = new FormData(event.currentTarget);
    const {id, revision} = roleEditor;
    void mutate<Role>(id ? "PATCH" : "POST", id ? rolesPath + "/" + id : rolesPath,
      {name: form.get("name"), permissions: form.getAll("permission"), revision},
      t("Rollen er gemt.", "The role was saved."), role => {
        setSelectedRoleID(role.id);
        setRoleEditor(undefined);
      }, canManageRoles);
  }

  function deleteCustomRole() {
    if (!selectedRole?.custom) return;
    void mutate("DELETE", rolesPath + "/" + selectedRole.id, {revision: selectedRole.revision},
      t("Rollen er slettet.", "The role was deleted."), () => {
        setSelectedRoleID("");
        setConfirmDeleteRole(false);
      }, canManageRoles);
  }

  function createAccount(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const input = Object.fromEntries(new FormData(event.currentTarget));
    void mutate("POST", directoryPath, input, t("Brugeren er oprettet.", "The user was created."), () => {
      setCreate(false);
      setSearch("");
      setOffset(0);
    });
  }

  function setRole(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!selected || !canEdit) return;
    const roleId = new FormData(event.currentTarget).get("roleId");
    void mutate("PATCH", directoryPath + "/" + selected.id, {roleId}, t("Rollen er gemt.", "The role was saved."), () => setEditRole(false));
  }

  function changeState(active: boolean) {
    if (!selected || !canEdit) return;
    void mutate("PATCH", directoryPath + "/" + selected.id, {active}, active ?
      t("Brugeren er aktiveret.", "The user was activated.") : t("Brugeren er deaktiveret.", "The user was deactivated."),
    () => setConfirmDisable(false));
  }

  const accountName = (account: Account) => account.username || account.email || account.id;
  const labels = new Map(roles.map(role => [role.id, role.name]));
  const status = (active: boolean) => <span className="status" data-state={active ? "available" : "unknown"}><i aria-hidden="true" />
    {active ? t("Aktiv", "Active") : t("Deaktiveret", "Disabled")}
  </span>;
  const permissions = selected?.active ? [...new Set(roles.filter(role => selected.roles.includes(role.id)).flatMap(role => role.permissions))].sort() : [];

  return <>
    <header className="page-heading">
      <div><h1>{t("Brugere og rettigheder", "Users and permissions")}</h1>
        <p>{t("Lokale brugere, tildelte organisationsroller og adgang.", "Local users, assigned organization roles and access.")}</p></div>
      {canManage && csrf && view === "users" && <button className="primary" type="button" aria-expanded={create}
        disabled={busy || !assignableRoles.length} onClick={() => { setCreate(!create); setMutationError(null); }}>
        {t("Opret bruger", "Create user")}
      </button>}
      {canManageRoles && view === "roles" && <button className="primary" type="button" aria-expanded={roleEditor?.id === ""}
        disabled={busy || !reading?.directory.assignablePermissions?.length} onClick={() => openRoleEditor()}>
        {t("Opret rolle", "Create role")}
      </button>}
    </header>
    <div className="platform-context media-context" role="group" aria-label={t("Adgangsvisninger", "Access views")}>
      <button type="button" className="filter" aria-pressed={view === "users"} disabled={busy} onClick={() => setView("users")}>{t("Brugere", "Users")}</button>
      <button type="button" className="filter" aria-pressed={view === "roles"} disabled={busy} onClick={() => setView("roles")}>{t("Roller", "Roles")}</button>
    </div>
    <PageSummary label={t("Adgangsoverblik", "Access overview")} items={[
      {label:query ? t("Brugere der matcher", "Matching users") : t("Brugere", "Users"), value:data?.total ?? "—", icon:"host"},
      {label:t("Organisationsroller", "Organization roles"), value:reading ? roles.length : "—", icon:"cluster"},
    ]} />
    {readError !== null && <p className="error" role="alert">{errorText(readError,t)}</p>}
    {mutationError !== null && <p className="error" role="alert">{errorText(mutationError,t)}</p>}
    {notice && <p className="empty" role="status">{notice}</p>}
    {view === "users" ? <>
      {create && <section className="surface" aria-label={t("Opret bruger", "Create user")}>
        <header className="section-heading"><h2>{t("Opret bruger", "Create user")}</h2></header>
        <form className="fields vm-fields" onSubmit={createAccount}>
          <label>{t("Brugernavn", "Username")}<input name="username" required maxLength={32} autoComplete="off" disabled={busy} /></label>
          <label>{t("Adgangskode", "Password")}<input name="password" type="password" required minLength={8} maxLength={512} autoComplete="new-password" disabled={busy} /></label>
          <label>{t("Organisationsrolle", "Organization role")}<select name="roleId" required defaultValue="" disabled={busy}>
            <option value="" disabled>{t("Vælg en rolle", "Choose a role")}</option>
            {assignableRoles.map(role => <option key={role.id} value={role.id}>{role.name}</option>)}
          </select></label>
          <div className="vm-heading-actions">
            <button type="button" className="secondary" disabled={busy} onClick={() => setCreate(false)}>{t("Annullér", "Cancel")}</button>
            <button type="submit" className="primary" disabled={busy}>{t("Gem bruger", "Save user")}</button>
          </div>
        </form>
      </section>}
      <div className="inventory-layout account-layout">
        <section className="surface" aria-label={t("Lokale brugere", "Local users")}>
          <header className="section-heading"><h2>{t("Lokale brugere", "Local users")}</h2></header>
          <div className="filters fleet-filters">
            <label><span className="sr-only">{t("Søg i brugere", "Search users")}</span>
              <input type="search" value={search} maxLength={160} placeholder={t("Søg efter brugernavn eller e-mail…", "Search by username or email…")}
                onChange={event => { setSearch(event.currentTarget.value); setOffset(0); selectAccount(""); }} />
            </label>
          </div>
          {data&&<StudioExplorer label={t("Adgangskort","Access map")} t={t} entries={data.accounts.map(a=>({
            id:a.id,title:accountName(a),icon:"user",note:a.roles.map(r=>labels.get(r)??r).join(", "),
            path:[{label:t("Bruger","User"),value:accountName(a)},{label:t("Roller","Roles"),value:a.roles.map(r=>labels.get(r)??r).join(", ")||"—"},
              {label:"Status",value:status(a.active)}],
            action:t("Vis bruger","View user"),open:busy?undefined:()=>selectAccount(a.id)
          }))}/>}
          {data?.accounts.length ? <div className="table-wrap">
            <table className="resource-table">
              <thead><tr><th scope="col">{t("Bruger", "User")}</th><th scope="col">{t("Roller", "Roles")}</th><th scope="col">Status</th>
                <th scope="col">{t("Seneste login", "Last sign-in")}</th></tr></thead>
              <tbody>{data.accounts.map(account => <tr key={account.id} data-selected={account.id === selectedID}>
                <th scope="row"><button type="button" className="resource-link workspace-link" aria-pressed={account.id === selectedID}
                  disabled={busy} onClick={() => selectAccount(account.id)}>{accountName(account)}</button></th>
                <td>{account.roles.map(role => labels.get(role) ?? role).join(", ") || "—"}</td>
                <td>{status(account.active)}</td>
                <td>{account.lastLogin ? date.format(new Date(account.lastLogin)) : "—"}</td>
              </tr>)}</tbody>
            </table>
          </div> : <p className="empty" role="status">{data ? t("Ingen brugere matcher søgningen.", "No users match the search.") :
            readError === null ? t("Henter brugere…", "Loading users…") : t("Brugerne kunne ikke hentes.", "Users could not be loaded.")}</p>}
          {(offset > 0 || data && offset + pageSize < data.total) && <div className="filters fleet-filters">
            <button type="button" className="secondary" disabled={offset === 0 || busy}
              onClick={() => { setOffset(Math.max(0,offset - pageSize)); selectAccount(""); }}>{t("Forrige side", "Previous page")}</button>
            <button type="button" className="secondary" disabled={!data || offset + pageSize >= data.total || busy}
              onClick={() => { setOffset(offset + pageSize); selectAccount(""); }}>{t("Næste side", "Next page")}</button>
          </div>}
        </section>
        <aside className="surface" aria-label={t("Brugerdetaljer", "User details")}>
          <header className="section-heading"><h2>{selected ? accountName(selected) : t("Brugerdetaljer", "User details")}</h2></header>
          {selected ? <>
            <dl className="properties">
              <dt>{t("Identitetskilde", "Identity source")}</dt><dd>{t("Lokal BBHyper-konto", "Local BBHyper account")}</dd>
              <dt>Status</dt><dd>{status(selected.active)}</dd>
              {selected.directory && <><dt>{t("Adgang","Access")}</dt><dd>{t("Styres af AD eller LDAP","Managed by AD or LDAP")}</dd></>}
              <dt>{t("Organisationsroller", "Organization roles")}</dt><dd>{selected.roles.map(role => labels.get(role) ?? role).join(", ") || "—"}</dd>
              <dt>{t("Seneste login", "Last sign-in")}</dt><dd>{selected.lastLogin ? date.format(new Date(selected.lastLogin)) : "—"}</dd>
            </dl>
            {canEdit && <div className="account-actions">
              {editRole ? <form className="update-controls" onSubmit={setRole}>
                <label>{t("Organisationsrolle", "Organization role")}<select name="roleId" required disabled={busy} defaultValue={selected.roles.length === 1 ? selected.roles[0] : ""}>
                  <option value="" disabled>{t("Vælg en rolle", "Choose a role")}</option>
                  {assignableRoles.map(role => <option key={role.id} value={role.id}>{role.name}</option>)}
                </select></label>
                <button className="secondary" type="button" disabled={busy} onClick={() => setEditRole(false)}>{t("Annullér", "Cancel")}</button>
                <button className="primary" type="submit" disabled={busy}>{t("Gem rolle", "Save role")}</button>
              </form> : confirmDisable ? <>
                <p>{t("Brugerens aktive sessioner afsluttes.", "The user’s active sessions will end.")}</p>
                <button className="secondary" type="button" disabled={busy} onClick={() => setConfirmDisable(false)}>{t("Annullér", "Cancel")}</button>
                <button className="secondary" type="button" disabled={busy} onClick={() => changeState(false)}>{t("Bekræft deaktivering", "Confirm deactivation")}</button>
              </> : <>
                <button className="secondary" type="button" disabled={busy} onClick={() => setEditRole(true)}>{t("Skift rolle", "Change role")}</button>
                {selected.active ?
                  <button className="secondary" type="button" disabled={busy} onClick={() => setConfirmDisable(true)}>{t("Deaktivér", "Deactivate")}</button> :
                  <button className="secondary" type="button" disabled={busy} onClick={() => changeState(true)}>{t("Aktivér", "Activate")}</button>}
              </>}
            </div>}
            {canEdit && selected.active && csrf && actorPermissions.includes("vms.create") && actorPermissions.includes("roles.manage") &&
              <TemplateAdmin key={selected.id} account={selected.id} hosts={hosts} csrf={csrf} t={t} />}
            {selected.active && actorPermissions.includes("inventory.read") && <InventoryAccess delegate={assignableRoles.some(role => role.id === "infrastructure-operator")} key={selected.id} account={selected.id}
              csrf={canEdit && assignableRoles.some(role => role.id === "read-only") ? csrf : undefined} t={t} />}
            <header className="section-heading"><h3>{t("Effektive organisationsrettigheder", "Effective organization permissions")}</h3></header>
            {permissions.length ? <ul className="account-permissions">{permissions.map(permission => <li key={permission}><code>{permission}</code></li>)}</ul> :
              <p className="empty">{selected.active ? t("Ingen tildelte organisationsrettigheder.", "No assigned organization permissions.") :
                t("En deaktiveret konto har ingen adgang.", "A disabled account has no access.")}</p>}
          </> : <p className="empty">{t("Vælg en bruger for at se rollen og adgangen.", "Select a user to view roles and access.")}</p>}
        </aside>
      </div>
    </> : <div className="inventory-layout account-layout">
      <section className="surface" aria-label={t("Roller og adgangsniveauer", "Roles and access levels")}>
        <header className="section-heading"><h2>{t("Roller og adgangsniveauer", "Roles and access levels")}</h2></header>
        <div className="table-wrap"><table className="resource-table">
          <thead><tr><th scope="col">{t("Rolle", "Role")}</th><th scope="col">{t("Rettigheder", "Permissions")}</th></tr></thead>
          <tbody>{roles.map(role => <tr key={role.id} data-selected={selectedRole?.id === role.id}>
            <th scope="row"><button type="button" className="resource-link workspace-link" aria-pressed={selectedRole?.id === role.id}
              disabled={busy} onClick={() => {
                setSelectedRoleID(role.id);
                setRoleEditor(undefined);
                setConfirmDeleteRole(false);
                setMutationError(null);
              }}>{role.name}</button></th><td>{role.permissions.length}</td>
          </tr>)}</tbody>
        </table></div>
      </section>
      {roleEditor && canManageRoles ? <aside className="surface" aria-label={t("Rediger rolle", "Edit role")}>
        <header className="section-heading"><h2>{roleEditor.id ? t("Rediger rolle", "Edit role") : t("Opret rolle", "Create role")}</h2></header>
        <RoleEditor key={roleEditor.id || "new"} role={roleEditor} catalog={reading?.directory.assignablePermissions ?? []}
          t={t} busy={busy} submit={saveCustomRole} cancel={() => {
            setRoleEditor(undefined);
            setMutationError(null);
            setRevision(value => value + 1);
          }} />
      </aside> : selectedRole && <aside className="surface" aria-label={t("Rolledetaljer", "Role details")}>
        <header className="section-heading"><h2>{selectedRole.name}</h2></header>
        {selectedRole.permissions.length > 0
          ? <ul className="account-permissions">{selectedRole.permissions.map(permission => <li key={permission}><code>{permission}</code></li>)}</ul>
          : <p className="empty">{t("Ingen rettigheder er valgt.", "No permissions are selected.")}</p>}
        {canManageRoles && selectedRole.custom && <div className="account-actions">
          {confirmDeleteRole ? <>
            <button type="button" className="secondary" disabled={busy} onClick={() => setConfirmDeleteRole(false)}>{t("Annullér", "Cancel")}</button>
            <button type="button" className="secondary" disabled={busy} onClick={deleteCustomRole}>{t("Bekræft sletning af rollen", "Confirm role deletion")}</button>
          </> : <>
            <button type="button" className="secondary" disabled={busy} onClick={() => openRoleEditor(selectedRole)}>{t("Rediger rolle", "Edit role")}</button>
            <button type="button" className="secondary" disabled={busy} onClick={() => setConfirmDeleteRole(true)}>{t("Slet rolle", "Delete role")}</button>
          </>}
        </div>}
      </aside>}
    </div>}
  </>;
}

function RoleEditor({ role, catalog, busy, submit, cancel, t }: {
  role: Role; catalog: string[]; busy: boolean; submit: (event: FormEvent<HTMLFormElement>) => void;
  cancel: () => void; t: Translate;
}) {
  const [filter, setFilter] = useState("");
  const query = filter.trim().toLowerCase();
  return <form className="fields role-editor" onSubmit={submit}>
    <label>{t("Rollenavn", "Role name")}<input name="name" defaultValue={role.name} required maxLength={120} disabled={busy} /></label>
    <label>{t("Find en rettighed", "Find a permission")}<input type="search" value={filter}
      onChange={event => setFilter(event.currentTarget.value)} /></label>
    <fieldset className="role-permissions" disabled={busy}>
      <legend>{t("Rettigheder", "Permissions")}</legend>
      {catalog.map(permission => <label key={permission} hidden={!permission.includes(query)}>
        <input type="checkbox" name="permission" value={permission} defaultChecked={role.permissions.includes(permission)} />
        <code>{permission}</code>
      </label>)}
      {query && !catalog.some(permission => permission.includes(query)) &&
        <p className="empty">{t("Ingen rettigheder matcher søgningen.", "No permissions match the search.")}</p>}
    </fieldset>
    <div className="vm-heading-actions">
      <button type="button" className="secondary" disabled={busy} onClick={cancel}>{t("Annullér", "Cancel")}</button>
      <button type="submit" className="primary" disabled={busy}>{t("Gem rolle", "Save role")}</button>
    </div>
  </form>;
}
