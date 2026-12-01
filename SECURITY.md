# Sikkerhed

Managements udviklingsmiljø anvender TLS, sikre sessionscookies, CSRF-validering og login-rate limiting. Credentials er krypteret med en separat masternøgle. Produktionsdata, private nøgler og logfiler med følsomme oplysninger hører til i den lokale installation.

Nodeagentens læsegrænseflade bruger mutual TLS og et unikt token. Den første appliance har lokale server- og klientidentiteter, der overføres til de relevante services gennem systemd credentials. Agentidentiteten verificeres ved hver opdatering af inventaret. Særskilt SSH-bootstrap og clusterbaseret certifikatudstedelse følger nodeinstallationen.

Målingseksporten bruger et tidsbegrænset Bearer-token med læseadgang til én organisations målinger. BBHyper gemmer tokenets SHA-256-digest og kontrollerer udløb og tilbagekaldelse ved hver hentning. Kun superadministratorer kan oprette og tilbagekalde tokens, og begge handlinger journalføres. Eksportens labels indeholder kun ressource-id, værts-id og ressourcetype.

QEMU kører i en systemd-enhed pr. VM med særskilt bruger og private socket- og datamapper. ISO-navne opløses inden for det betroede lokale mediebibliotek. Indlæste ISO-filer åbnes skrivebeskyttet. Hold den lokale management-adresse på et administrativt net.

Brug en privat sikkerhedsrapport til en bekræftet sårbarhed. Medtag berørt version, fejlforløb og en beskrivelse af konsekvensen. Redigér nøgler, credentials og identifikationsdata ud af vedhæftninger.
