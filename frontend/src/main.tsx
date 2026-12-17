import { StrictMode, useEffect, useState, type FormEvent } from "react";
import { createRoot } from "react-dom/client";
import { api, type Session } from "./api";
import { errorText, type Language, type Translate } from "./i18n";
import { Brand, Workspace } from "./workspace";
import "./style.css";
import "./dashboard.css";
import "./platform.css";
import "./studio.css";

function App() {
  const [language, setLanguage] = useState<Language>(() => localStorage.getItem("bbhyper-language") === "en" ? "en" : "da");
  const [theme, setTheme] = useState(() => localStorage.getItem("bbhyper-color-mode") === "dark" ? "dark" : "light");
  const [session, setSession] = useState<Session | null>(null);
  const [failure, setFailure] = useState<unknown>(null);
  const t: Translate = (da, en) => language === "da" ? da : en;

  useEffect(() => {
    document.documentElement.lang = language;
    document.documentElement.dataset.theme = theme;
    localStorage.setItem("bbhyper-language", language);
    localStorage.setItem("bbhyper-color-mode", theme);
  }, [language, theme]);

  async function loadSession() {
    setFailure(null);
    try { setSession(await api<Session>("/session")); }
    catch (error) { setFailure(error); }
  }

  useEffect(() => { void loadSession(); }, []);

  async function logout() {
    try {
      await api("/logout", "POST", undefined, session?.csrfToken);
      await loadSession();
    } catch (error) { setFailure(error); }
  }

  const preferences = <div className="preferences">
    <button type="button" className="header-button" onClick={() => setLanguage(language === "da" ? "en" : "da")} aria-label={t("Skift til engelsk", "Switch to Danish")}>{language === "da" ? "EN" : "DA"}</button>
    <button type="button" className="header-button" onClick={() => setTheme(theme === "dark" ? "light" : "dark")}>{theme === "dark" ? t("Lys tilstand", "Light mode") : t("Mørk tilstand", "Dark mode")}</button>
  </div>;

  return session?.user
    ? <Workspace user={session.user} csrf={session.csrfToken} language={language} t={t} preferences={preferences} onLogout={logout} sessionError={failure} />
    : <main className="access">
        <header className="global-bar platform-bar access-bar">
          <Brand /><span className="platform-title">{t("Virtualiseringsplatform", "Virtualization platform")}</span>{preferences}
        </header>
        <div className="access-layout">
          <div className="access-intro">
            <Brand />
            <p className="access-display">{t("Din infrastruktur.", "Your infrastructure.")}<br />{t("Ét samlet overblik.", "One place to manage it.")}</p>
            <p>{t("Administrer virtuelle maskiner, værter, netværk, lager og backup på tværs af dine datacentre.",
              "Manage virtual machines, hosts, networking, storage and backups across your datacenters.")}</p>
          </div>
          <section className="surface access-panel">
            <Brand />
            {session ? <Login oidc={session.oidc} setup={session.setupRequired} installerAccount={session.installerAccount === true} t={t} onDone={loadSession} /> : failure
              ? <div className="stack"><p className="error" role="alert">{errorText(failure, t)}</p><button className="secondary" onClick={loadSession}>{t("Prøv igen", "Retry")}</button></div>
              : <p role="status">{t("Henter session…", "Loading session…")}</p>}
          </section>
        </div>
      </main>;
}

function Login({ oidc, setup, installerAccount, t, onDone }: { oidc?: boolean; setup: boolean; installerAccount: boolean; t: Translate; onDone: () => Promise<void> }) {
  const [busy, setBusy] = useState(false);
  const [showPassword, setShowPassword] = useState(false);
  const [failure, setFailure] = useState<unknown>(null);
  const createAccount = setup && !installerAccount;
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy) return;
    const form = event.currentTarget;
    setBusy(true);
    setFailure(null);
    try {
      await api(setup ? "/setup" : "/login", "POST", Object.fromEntries(new FormData(form)));
      form.reset();
      await onDone();
    } catch (error) { setFailure(error); }
    finally { setBusy(false); }
  }
  return <form className="stack" onSubmit={submit}>
    <h1>{createAccount ? t("Opret administrator", "Create administrator") : t("Log ind", "Sign in")}</h1>
    {installerAccount && <p>{t("Brug kontoen fra installationsguiden.", "Use the account from the installation guide.")}</p>}
    <label>{setup ? t("Brugernavn", "Username") : t("Brugernavn eller e-mail", "Username or email")}<input name="username" required autoComplete="username" autoCapitalize="none" spellCheck={false} /></label>
    <div className="access-password">
      <label>{t("Adgangskode", "Password")}
        <input type={showPassword ? "text" : "password"} name="password" required minLength={createAccount ? 8 : undefined}
          autoComplete={createAccount ? "new-password" : "current-password"} />
      </label>
      <button type="button" className="workspace-link" onClick={() => setShowPassword(value => !value)}>
        {showPassword ? t("Skjul", "Hide") : t("Vis", "Show")}
        <span className="sr-only"> {t("adgangskode", "password")}</span>
      </button>
    </div>
    {failure !== null && <p className="error" role="alert">{errorText(failure, t)}</p>}
    <button className="primary" disabled={busy}>{busy ? t("Arbejder…", "Working…") : createAccount ? t("Opret administrator", "Create administrator") : t("Log ind", "Sign in")}</button>
    {oidc && !setup && <>
      <a className="workspace-link" href="/api/v1/oidc/start?factor=webauthn">{t("Log ind med sikkerhedsnøgle eller adgangsnøgle", "Sign in with a security key or passkey")}</a>
      <a className="workspace-link" href="/api/v1/oidc/start?factor=totp">{t("Log ind med engangskode", "Sign in with an authenticator app")}</a>
      {location.search === "?oidc=failed" && <p role="alert">{t("Login blev afvist. Prøv igen, eller kontakt administratoren, hvis du har mistet din nøgle.", "Sign-in failed. Try again or contact your administrator if you lost your key.")}</p>}
    </>}
  </form>;
}

createRoot(document.getElementById("root")!).render(<StrictMode><App /></StrictMode>);
