import { StrictMode, useEffect, useState, type FormEvent } from "react";
import { createRoot } from "react-dom/client";
import { api, type Session } from "./api";
import { errorText, type Language, type Translate } from "./i18n";
import { Brand, Workspace } from "./workspace";
import "./style.css";
import "./dashboard.css";

function App() {
  const [language, setLanguage] = useState<Language>(() => localStorage.getItem("bbhyper-language") === "en" ? "en" : "da");
  const [theme, setTheme] = useState(() => localStorage.getItem("bbhyper-color-mode") === "light" ? "light" : "dark");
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
        <header className="global-bar"><Brand />{preferences}</header>
        <section className="surface access-panel">
          {session ? <Login setup={session.setupRequired} installerAccount={session.installerAccount === true} t={t} onDone={loadSession} /> : failure
            ? <div className="stack"><p className="error" role="alert">{errorText(failure, t)}</p><button className="secondary" onClick={loadSession}>{t("Prøv igen", "Retry")}</button></div>
            : <p>{t("Henter session…", "Loading session…")}</p>}
        </section>
      </main>;
}

function Login({ setup, installerAccount, t, onDone }: { setup: boolean; installerAccount: boolean; t: Translate; onDone: () => Promise<void> }) {
  const [busy, setBusy] = useState(false);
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
    <label>{t("Adgangskode", "Password")}<input type="password" name="password" required minLength={createAccount ? 8 : undefined} autoComplete={createAccount ? "new-password" : "current-password"} /></label>
    {failure !== null && <p className="error" role="alert">{errorText(failure, t)}</p>}
    <button className="primary" disabled={busy}>{busy ? t("Arbejder…", "Working…") : createAccount ? t("Opret administrator", "Create administrator") : t("Log ind", "Sign in")}</button>
  </form>;
}

createRoot(document.getElementById("root")!).render(<StrictMode><App /></StrictMode>);
