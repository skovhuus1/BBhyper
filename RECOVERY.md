# Gendannelse

Gem kopi af `/etc/bbhyper`, `/etc/bbhyper-agent` og `/var/lib/bbhyper/credentials` uden for systemdisken. PostgreSQL-backup og den tilhørende masternøgle skal følges ad. Gem kopien krypteret.

Map VM’ens UUID i `/etc/bbhyper/vms` til dens vedvarende systemd-datamappe. Kopiér en VM’s disk, efter den er stoppet eller efter en valideret konsistent storage-snapshot. Bevar disk og definition som sæt med checksum og tidspunkt. Brug separate arbejdskopier til inspektion af beskadigede images.

Afprøv gendannelse på en separat testvært, før adgang og konfiguration flyttes tilbage. Genbrug af lager skal verificeres skrivebeskyttet før tildeling af skriveejerskab. Det udvidede forløb for tab af systemdisk, storage discovery og automatisk rekonstruktion er fastlagt i [Master-MVP v1.0](docs/specifikation.md).

Åbn **Drift → Gendannelsescenter** for at finde bevarede virtuelle diske, analysere en QCOW2-disk skrivebeskyttet eller følge genregistrering og kontrol efter tab af quorum. Gå til quorumværten for at afslutte gendannelsen med en frisk isoleringskvittering. [Gennemgå VM’erne før normal drift](INSTALLATION.md#gennemgå-vmerne-før-normal-drift)
