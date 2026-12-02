import { useState } from "react";
import type { ISOURLAuth } from "./api";
import type { Translate } from "./i18n";

export function readISOURLAuth(form: FormData): ISOURLAuth | undefined {
  const kind = form.get("iso-auth-kind");
  if (kind !== "basic" && kind !== "bearer") return undefined;
  return {
    kind,
    username: kind === "basic" ? String(form.get("iso-auth-user") ?? "") : undefined,
    secret: String(form.get("iso-auth-secret") ?? ""),
  };
}

export function ISOURLAuthFields({ t }: { t: Translate }) {
  const [kind, setKind] = useState<"none" | "basic" | "bearer">("none");
  return <>
    <label>{t("Godkendelse hos kilden", "Source authentication")}
      <select name="iso-auth-kind" value={kind} onChange={event => {
        const value = event.target.value;
        if (value === "basic" || value === "bearer" || value === "none") setKind(value);
      }}>
        <option value="none">{t("Ingen", "None")}</option>
        <option value="basic">{t("Brugernavn og adgangskode", "Username and password")}</option>
        <option value="bearer">Bearer-token</option>
      </select>
    </label>
    {kind === "basic" && <label>{t("Kildens brugernavn", "Source username")}
      <input name="iso-auth-user" maxLength={256} autoComplete="off" required />
    </label>}
    {kind !== "none" && <>
      <label>{kind === "basic" ? t("Kildens adgangskode", "Source password") : t("Kildens token", "Source token")}
        <input key={kind} name="iso-auth-secret" type="password" maxLength={2048} autoComplete="new-password" required />
      </label>
      <p className="field-note full">{t("HTTPS-kilden skal være godkendt på destinationsværten.",
        "The HTTPS source must be approved on the destination host.")}</p>
    </>}
  </>;
}
