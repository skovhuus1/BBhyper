# Sikkerhed

Managements udviklingsmiljø anvender TLS, sikre sessionscookies, CSRF-validering og login-rate limiting. Credentials er krypteret med en separat masternøgle. Produktionsdata, private nøgler og logfiler med følsomme oplysninger hører til i den lokale installation.

Nodeagentens nuværende læsegrænseflade bruger dedikeret TLS-tillid og unikt token. Den verificerer agentidentitet, også ved senere opdatering af inventaret. Mutual TLS og særskilt SSH-bootstrap bliver del af nodeinstallationen.

QEMU kører i en systemd-enhed pr. VM med særskilt bruger og private socket- og datamapper. ISO-navne opløses inden for det betroede lokale mediebibliotek. Indlæste ISO-filer åbnes skrivebeskyttet. Hold den lokale management-adresse på et administrativt net.

Brug en privat sikkerhedsrapport til en bekræftet sårbarhed. Medtag berørt version, fejlforløb og en beskrivelse af konsekvensen. Redigér nøgler, credentials og identifikationsdata ud af vedhæftninger.
