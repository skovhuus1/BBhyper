# Afprøv BBHyper 1.0.0-beta.1

Brug en separat amd64-testvært med KVM og en tom systemdisk. Gem en separat backup af VM’er og konfiguration, og afprøv gendannelse før en opgradering. Betaen er ikke en produktionsgodkendelse.

## Ny installation

1. Find **v1.0.0-beta.1** på [udgivelsessiden](https://github.com/skovhuus1/BBhyper/releases). Hvis den mangler, er pakken endnu ikke offentliggjort. Brug kun de offentliggjorte, signerede filer.
2. Hent ISO, manifest, signatur og SHA256SUMS. Brug den aktuelle offentlige testnøgle fra dev.162. Kontrollér nøglens SHA-256 mod en separat betroet kopi. Se [kontrol af nøglen](../INSTALLATION.md#ny-udviklingsnøgle-fra-dev162). Kør kontrollen i mappen med filerne med en eksisterende betroet BBHyper-klient.

```bash
bbhyper-release verify --manifest release-manifest.json --signature release-manifest.sig \
  --public-key bbh-development-dev162-ed25519.pem --directory . --artifact BBHyper-amd64.iso
```

3. Stop ved fejl. Start fra ISO via BIOS eller UEFI. Vælg **Alt-i-én** til en enkelt vært. Kontrollér diskens identitet, før du bekræfter installationen. Den valgte disk overskrives.
4. Åbn panelet på den viste HTTPS-adresse, kontrollér versionen og se efter tilgængeligt lager. Opret en test-VM med utagget LAN på et isoleret testnet med DHCP. Kontrollér IP, DNS, browserkonsol og genstart fra disk uden ISO.

## Opgradér fra dev.169

1. Kontrollér, at ingen tidligere opdatering afventer genstart. Afslut eller annullér en gammel plan, før du godkender en ny.
2. Vælg **Opdateringer → Kanal → Beta → Søg efter opdateringer**. En manuelt valgt ældre kilde kan kræve ændring af konfigurationen. Standardkilden er update.boltbytes.com.
3. Kontrollér versionen, vælg **Hent og klargør**, og gennemgå lokale konfigurationsændringer. Stop aktive LXC-containere, og vælg normal nedlukning eller en egnet målnode for hver VM. **Vent** bevarer en eksisterende plan.
4. Efter genstart kontrolleres version, lager, net, opgaver og VM’er. Start manuelt de gæster, der ikke har automatisk start. Kontrollér, at Beta stadig er valgt, og at den installerede version ikke tilbydes igen.
5. Hvis testen fejler, stands videre udrulning. Gem opgave-id og fejltekst uden tokens. Gendan den sidste verificerede backup i et isoleret miljø. Kanalskift er ikke en nedgradering.

## Grænser for testen

| Område | Hvad skal kontrolleres |
|---|---|
| GPU og vGPU | Under **VM → Indstillinger** vises reservation og IOMMU-gruppe. Kontrollér den faktiske driver og belastning i gæsten. En ældre agent kan mangle oplysninger. |
| Flytning | Kontrollér delt lager, CPU og målnode. Frigiv først dedikerede PCI-enheder. En enkelt vært kan ikke migrere til sig selv. |
| Fysisk hardware | Godkend først en konkret GPU og producentprofil efter belastning, isolering og frigivelse på den relevante hardware. |
| Drift ved fejl | Fysisk strømsvigt, diskudfald, HA ved værtsnedbrud og synkron Fault Tolerance kræver yderligere validering. |

[Installationsvejledning](../INSTALLATION.md) · [Testbeskrivelse](../TESTING.md) · [Produktionskriterier](specifikation.md#46-definition-of-done)
