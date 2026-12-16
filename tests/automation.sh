#!/bin/bash
set -euo pipefail
umask 077
read -r password
server=$1
admin=$2
viewer=$3
actor=$4
work=$(mktemp -d)
export BBHYPER_SESSION_FILE="$work/session"
cleanup(){
    if [[ -f $BBHYPER_SESSION_FILE ]]; then bbhyper-automation logout || true; fi
    rm -rf -- "$work"
}
trap cleanup EXIT
cp ../../automation/{policy.tf,policy.yml} "$work/"
cp -r ../../automation/library "$work/"
cd "$work"
export TF_VAR_policy_id=$(cat /proc/sys/kernel/random/uuid)
export TF_VAR_policy_name="Automation-$TF_VAR_policy_id"
export TF_VAR_minimum_free_gib=10
export CHECKPOINT_DISABLE=1 TF_IN_AUTOMATION=true ANSIBLE_NOCOLOR=1
dir="$work/providers/bbhyper.local/platform/bbhyper/0.1.0/linux_amd64"
mkdir -p "$dir"
cp "$(command -v bbhyper-automation)" "$dir/terraform-provider-bbhyper_v0.1.0"
terraform init -input=false -plugin-dir="$work/providers"
policy(){
    printf '{"id":"%s","name":"%s","requirements":{"minimumFreeGiB":%s,"media":"any"}}' \
        "$TF_VAR_policy_id" "$TF_VAR_policy_name" "$1" | bbhyper-automation policy "$2"
}
play(){
    ansible-playbook -i localhost, policy.yml -e "policy_id=$TF_VAR_policy_id policy_name=$TF_VAR_policy_name minimum_free_gib=$1" "${@:2}"
}
login(){ printf '%s\n' "$password" | bbhyper-automation login "$server" "$1"; }
login "$viewer"
if policy 1 present 2>denied; then exit 1; fi
grep -q 'HTTP 403' denied
bbhyper-automation logout
login "$admin"
terraform apply -auto-approve -input=false
terraform plan -input=false -detailed-exitcode
policy 10 present | jq -e --arg actor "$actor" '.changed==false and .actor==$actor and .policy.revision==1'
policy 15 check | jq -e '.changed==true'
policy 15 present | jq -e '.changed and .policy.revision==2'
policy 15 present | jq -e '.changed==false and .policy.revision==2'
play 20 --check | grep 'changed=1'
policy 15 get | jq -e '.policy.revision==2'
play 20 | grep 'changed=1'
play 20 | grep 'changed=0'
policy 20 get | jq -e '.policy.revision==3 and .policy.requirements.minimumFreeGiB==20'
export TF_VAR_minimum_free_gib=25
terraform apply -auto-approve -input=false
terraform plan -input=false -detailed-exitcode
policy 25 get | jq -e --arg id "$TF_VAR_policy_id" '.policy.id==$id and .policy.revision==4 and .policy.requirements.minimumFreeGiB==25'
terraform destroy -auto-approve -input=false
policy 25 get | jq -e '.policy==null'
bbhyper-automation logout
echo BBHYPER_AUTOMATION_OK
