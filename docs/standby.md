# Automatisk standby

Funktionen er slået fra uden BBHYPER_STANDBY_DIR på managementtjenesten. Brug kun dedikerede compute-værter, der ikke har quorumstemme, unikke data, lageransvar eller tjenester uden for BBHyper. Den tidsbegrænsede erklæring statelessNonVoter kommer fra driftsansvarlig. Den kan ikke udledes alene af antallet af synlige værter.

Brug en privat mappe uden for Git og én fil med agentens UUID og endelsen .json. Giv kun tjenestekontoen læseadgang. Brug et betroet CA-certifikat i PEM-format og en separat Redfish-konto med begrænset adgang til strømstyring af den pågældende maskine. Kontrollér sammenhængen mellem agent og fysisk system-UUID før tilmelding.

```json
{
  "agent": "<agent-uuid>",
  "statelessNonVoter": true,
  "validUntil": "<UTC-tid i RFC3339-format>",
  "ca": "<PEM>",
  "secret": "<lokal hemmelighed>",
  "target": {
    "clusterId": "<klynge-uuid>",
    "origin": "https://bmc.example.invalid",
    "systemPath": "/redfish/v1/Systems/compute",
    "systemUuid": "<system-uuid>",
    "username": "<konto>"
  }
}
```

Vælg først advisory i cluster_policy. Undersøg decision og kontrollér reserve_mib, der er den krævede frie RAM efter konsolidering. Ved automatic og consolidate kræves en tom vært og mindst to andre friske værter med bekræftet quorum. Planlagte lokale backups og replikering blokerer standby. BMC skal annoncere GracefulShutdown og On og være indstillet til AlwaysOff ved genetablering af strøm. Ingen tvungen nedlukning.

worker_power gemmer ønsket overgang inden afsendelse. Ved udløb, kapacitetsbehov eller deaktivering bevares adgang til opvågning. Behold fil og konto indtil worker_power er tom og værten er tilgængelig. Kontrollér både BMC og agent ved uafklaret status. Udeblevet godkendelse af en ekstern ændring kræver kontrol af den faktiske strømtilstand.
