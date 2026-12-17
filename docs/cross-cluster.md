# Liveflytning mellem klynger

Denne profil er beregnet til to klynger under samme BBHyper-organisation, som har fælles QCOW2-lager med distribuerede låse og trusted-xattr. VM'ens oprindelige kvorum bevarer ejerskabsregistret. Adgang til dette kvorum skal også bevares efter flytningen. Kun live-kompatible værter accepteres.

På målet skal VM'en være stoppet med samme id, hjemmeklyngens ownership, samme virtuelle hardware og adgang til samme systemdisk. Angiv lokale portgrupper i mål-VM'ens definition. Opret `/etc/bbhyper/federation/<vm-uuid>` som root med rettigheder 0700. Brug en særskilt autoriseret klientidentitet til hjemmekvorummet. Læg `quorum.json`, `ca.pem`, `client.pem`, `client-key.pem` og `mapping.json` her, alle som root med 0600. Bevar målets lokale `/etc/bbhyper/ownership`. Brug kun betroede klynger.

```json
{
 "HomeCluster":"<hjemmeklyngens uuid>",
 "LocalCluster":"<målklyngens uuid>",
 "VM":"<vm-uuid>",
 "Node":"<målets agent-uuid>",
 "Ports":[{"Slot":0,"Home":10,"Local":28,"HomeGeneration":"<kildegruppens revision>","LocalGeneration":"<målgruppens revision>"}]
}
```

Angiv alle kort i rækkefølge. De to grupper skal give adgang til det samme L2-net. Trafikpolitikker, kortmodel og begrænsninger bevares. Uoverensstemmelser afviser flytningen.

En lokal superadministrator kan sende `POST /api/v1/cross-cluster/<ny-operations-uuid>` med session og CSRF-header. Angiv værts-id'er fra inventaret i `{"source":"<værts-id>","target":"<værts-id>","vm":"<vm-uuid>"}`. Følg med GET på samme sti. Ved `paused` skal samme POST genbruges efter kontrol af forbindelsen. En afvist forprøve giver `rejected`. Efter godkendt forprøve gemmes overdragelsen før overførsel af RAM via mTLS. Målet genoptager først kørslen efter kvorummets kvittering. `completed` kræver bekræftet drift på målet.
