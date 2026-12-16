# Kontrolleret tilbageflytning

Denne funktion dækker én selvstændig QCOW2-systemdisk og to klyngenoder med samme VM-definition, samme netværksgrupper og fungerende etcd-kvorum. Begge noder skal være tilgængelige. Funktionen kræver nedetid under kopieringen.

1. Efter overtagelse på sekundær skal den oprindelige primær være stoppet. Monter primærens inaktive VM-mappe på sekundær under `/mnt/bbhyper-replicas/<primærens node-uuid>/<vm-uuid>`. Mappen skal give direkte adgang til primærens faktiske `disk.qcow2`. Brug kun et administrativt beskyttet filsystem med fælles OFD-låse, trusted-xattr og atomisk RENAME_EXCHANGE. Der skal være plads til begge billeder. Bevar primærens disk-ejer og filrettigheder. En root-ejet kopi eller en gruppe- eller verdensskrivbar disk bliver afvist før overdragelse.
2. Luk gæsten kontrolleret på sekundær. Kør `bbhyper-compute rollout-move` på primær med JSON på standard input. Erstat alle pladsholdere. Brug en ny operations-UUID og arkivér svaret.

```json
{"phase":"prepare","operation":"<uuid>","vm":{"clusterId":"<klynge>","id":"<vm>"},"source":"<sekundær>","target":"<primær>"}
```

3. Giv hele svaret uændret som standard input til `bbhyper-compute replica-release` på sekundær. Kvorummet spærrer begge starttilladelser under kopieringen. Efter fuld sammenligning og synkronisering udskiftes det gamle billede atomisk. Det gemmes under `.prior-<operation>-<tilfældig værdi>`. Ved afbrydelse skal samme svar genbruges. Kontrollér plads til en ekstra kopi ved genoptagelse.
4. Efter kvittering ændres kun `phase` til `activate` og svaret sendes til `bbhyper-compute rollout-move` på primær. Gentag med `verify`. Bekræft tjenesternes data i gæsten, før den tidligere disk arkiveres.

Et mislykket forsøg efter kvorumreservationen kan efterlade begge noder spærret indtil samme overdragelse er genoptaget. Genstart aldrig en tidligere kopi uden kvorummets tilladelse.
