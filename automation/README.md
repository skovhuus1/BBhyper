# VM-lagerpolitikker

Byg i mappen `automation` på Linux. Du skal have en konto med adgang til administration af ZFS. Automatisk balancering kræver desuden ret til at flytte VM-lager. Brug et DNS-navn eller en IP-adresse med et gyldigt certifikat. Ved intern CA kan du angive CA-filen i `SSL_CERT_FILE`.

```bash
go test ./...
go build -o ./bbhyper-automation .
export PATH="$PWD:$PATH"
export BBHYPER_SESSION_FILE="$(mktemp -d)/session"
read -rs -p "Adgangskode " password
printf '%s\n' "$password" | bbhyper-automation login https://panel.example.org admin
unset password
trap 'bbhyper-automation logout' EXIT
export TF_VAR_policy_id="$(cat /proc/sys/kernel/random/uuid)"
export TF_VAR_policy_name='SSD pool'
export TF_VAR_minimum_free_gib=10
```

Sessionen opbevares i en privat fil uden for projektet. Kør `bbhyper-automation logout` efter brug. Brug det samme politik-id ved genkørsel. Gem id’et uden for testmiljøet, hvis politikken skal genbruges. Vælg en af metoderne herunder.

## CLI

```bash
printf '{"id":"%s","name":"SSD pool","requirements":{"minimumFreeGiB":10,"media":"any"}}' "$TF_VAR_policy_id" |
  bbhyper-automation policy present
```

`get`, `check`, `present`, `check-absent` og `absent` læser JSON fra standardinput. Til opslag og arkivering er `id` tilstrækkeligt. Et positivt `revision` kræver den præcise revision. Ved ændring sendes hele den ønskede politik. Udeladte valg får standardværdier. `absent` arkiverer politikken. Det oprindelige id kan derefter ikke genbruges.

## Terraform

```bash
dir="$PWD/providers/bbhyper.local/platform/bbhyper/0.1.0/linux_amd64"
mkdir -p "$dir"
cp bbhyper-automation "$dir/terraform-provider-bbhyper_v0.1.0"
terraform init -plugin-dir="$PWD/providers"
terraform plan
terraform apply
```

Eksemplet er til Linux amd64. Ved eksisterende politik skal du først køre `terraform import bbhyper_storage_policy.managed "$TF_VAR_policy_id"`. `terraform destroy` arkiverer politikken.

## Ansible

```bash
ansible-playbook -i localhost, policy.yml --check -e "policy_id=$TF_VAR_policy_id" -e 'policy_name="SSD pool"' -e minimum_free_gib=10
```

Fjern `--check` for at udføre ændringen. Modulet i `library` kører på controlleren. Brug `state: absent` til arkivering. Valgene `media`, `vdev_failures`, `pool_guids` og `automatic_balancing` findes i både Terraform og Ansible.
