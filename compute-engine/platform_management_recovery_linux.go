//go:build linux

package compute

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"filippo.io/age"
	"virtualization-platform/backup-engine"
	"virtualization-platform/host-os"
)

const managementRecoveryDirectory = "/var/lib/bbhyper/management-recovery"
const managementRecoveryPending = "pending.json"
const managementRecoveryCompleted = "completed.json"

var managementRecoveryUnits = []string{"bbh-web.service", "bbh-manager.service", "bbh-agent.service"}

const recoveryMasterKey = "var/lib/bbhyper/credentials/master-key"
const recoveryControllerCert = "var/lib/bbhyper/credentials/controller/tls.crt"
const recoveryControllerKey = "var/lib/bbhyper/credentials/controller/tls.key"
const recoveryAgentID = "etc/bbhyper-agent/agent-id"
const recoveryAgentToken = "etc/bbhyper-agent/token"
const recoveryAgentCert = "etc/bbhyper-agent/tls.crt"
const recoveryAgentKey = "etc/bbhyper-agent/tls.key"

var managementRecoveryCredentialPaths = []string{
	recoveryMasterKey, recoveryControllerCert, recoveryControllerKey, recoveryAgentID, recoveryAgentToken, recoveryAgentCert, recoveryAgentKey,
}

type ManagementRecoveryResult struct {
	SourceNode        string `json:"sourceNode"`
	SourceVersion     string `json:"sourceVersion"`
	State             string `json:"state"`
	PreservedDatabase string `json:"preservedDatabase,omitempty"`
}

type managementRecoveryPlan struct {
	SourceNode string `json:"sourceNode"`
	Digest     string `json:"digest"`
	Original   string `json:"originalDatabase"`
	Candidate  string `json:"candidateDatabase"`
}

type managementRecoverySource struct {
	receipt backup.PlatformMetadataReceipt
	files   map[string][]byte
	dump    string
}

func RecoverPlatformManagement(ctx context.Context, archive, digest, sourceNode string, apply bool, versionCompatible func(string) bool, identities ...age.Identity) (ManagementRecoveryResult, error) {
	if os.Geteuid() != 0 || !ValidMediaDigest(digest) || !ValidID(sourceNode) {
		return ManagementRecoveryResult{}, errors.New("management recovery requires root and a valid archive digest and source node UUID")
	}
	if hostos.InstallationRole() != hostos.RoleAllInOne {
		return ManagementRecoveryResult{}, errors.New("management recovery requires an installed all-in-one host")
	}
	if err := os.Mkdir(managementRecoveryDirectory, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return ManagementRecoveryResult{}, err
	}
	if !trustedImportDir(managementRecoveryDirectory) {
		return ManagementRecoveryResult{}, errors.New("the management recovery directory must be private and root owned")
	}
	result := ManagementRecoveryResult{}
	err := WithDefinitionLock(ctx, managementRecoveryDirectory, apply, func() error {
		scratch, err := os.MkdirTemp(managementRecoveryDirectory, ".source-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(scratch)
		staged := filepath.Join(scratch, "archive")
		source, err := stageManagementRecovery(ctx, archive, digest, sourceNode, staged, versionCompatible, identities)
		if err != nil {
			return err
		}
		defer source.clear()
		plan := managementRecoveryPlan{SourceNode: sourceNode, Digest: digest,
			Original: "bbh_pristine_" + digest[:24], Candidate: "bbh_recovery_" + digest[:24]}
		result = ManagementRecoveryResult{SourceNode: sourceNode, SourceVersion: source.receipt.PlatformVersion}
		return recoverNativeManagement(ctx, plan, source, apply, &result)
	})
	if err != nil {
		return ManagementRecoveryResult{}, err
	}
	return result, nil
}

func stageManagementRecovery(ctx context.Context, archive, digest, sourceNode, staged string, versionCompatible func(string) bool, identities []age.Identity) (managementRecoverySource, error) {
	receipt, err := backup.StagePlatformMetadata(ctx, archive, digest, staged, identities...)
	if err != nil {
		return managementRecoverySource{}, err
	}
	if receipt.Node != sourceNode || !receipt.Database {
		return managementRecoverySource{}, errors.New("the verified archive must contain management data from the specified source node")
	}
	if versionCompatible == nil || !versionCompatible(receipt.PlatformVersion) {
		return managementRecoverySource{}, errors.New("install a BBHyper version at least as recent as the metadata archive")
	}
	state := managementRecoverySource{receipt: receipt, dump: filepath.Join(staged, "management.pgcustom"),
		files: make(map[string][]byte, len(managementRecoveryCredentialPaths))}
	ok := false
	defer func() {
		if !ok {
			state.clear()
		}
	}()
	for _, name := range managementRecoveryCredentialPaths {
		path := filepath.Join(staged, "node", name)
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > 32*1024 {
			return managementRecoverySource{}, fmt.Errorf("the archive is missing a valid credential at %s", name)
		}
		state.files[name], err = os.ReadFile(path)
		if err != nil {
			return managementRecoverySource{}, err
		}
	}
	if strings.TrimSpace(string(state.files[recoveryAgentID])) != sourceNode || len(bytes.TrimSpace(state.files[recoveryAgentToken])) < 32 {
		return managementRecoverySource{}, errors.New("the archive contains a different agent identity or an invalid agent token")
	}
	key, err := state.masterKey()
	if err != nil {
		return managementRecoverySource{}, err
	}
	clear(key)
	if err := checkRecoveryCertificate(state.files[recoveryControllerCert], state.files[recoveryControllerKey], x509.ExtKeyUsageClientAuth); err != nil {
		return managementRecoverySource{}, fmt.Errorf("verify archived controller certificate: %w", err)
	}
	if err := checkRecoveryCertificate(state.files[recoveryAgentCert], state.files[recoveryAgentKey], x509.ExtKeyUsageServerAuth); err != nil {
		return managementRecoverySource{}, fmt.Errorf("verify archived agent certificate: %w", err)
	}
	ok = true
	return state, nil
}

func (source managementRecoverySource) masterKey() ([]byte, error) {
	encoded := bytes.TrimSpace(source.files[recoveryMasterKey])
	key := make([]byte, base64.StdEncoding.DecodedLen(len(encoded)))
	count, err := base64.StdEncoding.Decode(key, encoded)
	if err != nil || count != 32 {
		clear(key)
		return nil, errors.New("the archive does not contain a valid management master key")
	}
	return key[:count], nil
}

func (source managementRecoverySource) clear() {
	for _, secret := range source.files {
		clear(secret)
	}
}

func checkRecoveryCertificate(certPEM, keyPEM []byte, usage x509.ExtKeyUsage) error {
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil || pair.Leaf == nil {
		return errors.New("the certificate and private key do not match")
	}
	now := time.Now()
	if now.Before(pair.Leaf.NotBefore) || now.After(pair.Leaf.NotAfter) ||
		len(pair.Leaf.ExtKeyUsage) != 1 || pair.Leaf.ExtKeyUsage[0] != usage ||
		pair.Leaf.VerifyHostname("127.0.0.1") != nil {
		return errors.New("the native loopback certificate is expired or has different usage")
	}
	return nil
}

func recoverNativeManagement(ctx context.Context, plan managementRecoveryPlan, source managementRecoverySource, apply bool, result *ManagementRecoveryResult) error {
	dir := managementRecoveryDirectory
	var pending, completed managementRecoveryPlan
	if err := readPrivateJobRecord(dir, managementRecoveryPending, &pending); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := readPrivateJobRecord(dir, managementRecoveryCompleted, &completed); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if (pending != (managementRecoveryPlan{}) && pending != plan) || (completed != (managementRecoveryPlan{}) && completed != plan) {
		return errors.New("this host already has a recovery operation for a different archive")
	}
	if completed == plan && pending == (managementRecoveryPlan{}) {
		result.State, result.PreservedDatabase = "already-recovered", plan.Original
		if apply {
			return startRecoveredManagement(ctx)
		}
		return nil
	}
	if pending == (managementRecoveryPlan{}) {
		if err := verifyFreshManagementDatabase(ctx); err != nil {
			return err
		}
		for _, name := range []string{plan.Original, plan.Candidate} {
			exists, err := recoveryDatabaseExists(ctx, name)
			if err != nil {
				return err
			}
			if exists {
				return fmt.Errorf("recovery database name %s is already in use", name)
			}
		}
	}
	if !apply {
		result.State = "ready"
		if pending == plan {
			result.State = "pending"
		}
		return nil
	}
	if err := verifyManagementRecoveryUnits(ctx); err != nil {
		return err
	}
	if err := verifyManagementRecoveryDestinations(); err != nil {
		return err
	}
	if pending == (managementRecoveryPlan{}) {
		if err := writeManagementRecoveryRecord(managementRecoveryPending, plan); err != nil {
			return err
		}
	}
	if err := runManagementRecoverySystemctl(ctx, append([]string{"stop"}, managementRecoveryUnits...)...); err != nil {
		return err
	}
	if err := replaceManagementDatabase(ctx, plan, source); err != nil {
		return err
	}
	if err := installRecoveredManagementCredentials(source); err != nil {
		return err
	}
	if err := writeManagementRecoveryRecord(managementRecoveryCompleted, plan); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(dir, managementRecoveryPending)); err != nil {
		return err
	}
	if err := SyncDefinitions(dir); err != nil {
		return err
	}
	if err := startRecoveredManagement(ctx); err != nil {
		return err
	}
	result.State, result.PreservedDatabase = "recovered", plan.Original
	return nil
}

func writeManagementRecoveryRecord(name string, plan managementRecoveryPlan) error {
	data, err := json.Marshal(plan)
	if err != nil {
		return err
	}
	return writeRuntimeFile(filepath.Join(managementRecoveryDirectory, name), data, 0600, true)
}

func verifyManagementRecoveryUnits(ctx context.Context) error {
	for _, unit := range managementRecoveryUnits {
		path := filepath.Join("/etc/systemd/system", unit)
		if err := runtimeFile(path); err != nil {
			return err
		}
		file, err := os.ReadFile(path)
		condition := "\nConditionPathExists=!" + managementRecoveryDirectory + "/" + managementRecoveryPending + "\n"
		if err != nil || !bytes.Contains(file, []byte(condition)) {
			return fmt.Errorf("%s must be updated before platform management recovery", unit)
		}
	}
	return runManagementRecoverySystemctl(ctx, "daemon-reload")
}

func verifyManagementRecoveryDestinations() error {
	for _, path := range []string{"/etc/bbhyper-agent", "/var/lib/bbhyper/credentials", "/var/lib/bbhyper/credentials/controller"} {
		if !trustedImportDir(path) {
			return fmt.Errorf("the native credential directory %s is unavailable or not private", path)
		}
	}
	for _, path := range append(append([]string{}, managementRecoveryCredentialPaths...), "etc/bbhyper-agent/controller-ca.crt") {
		if err := runtimeFile("/" + path); err != nil {
			return err
		}
	}
	return nil
}

func installRecoveredManagementCredentials(source managementRecoverySource) error {
	for _, path := range managementRecoveryCredentialPaths {
		mode := os.FileMode(0600)
		if path == recoveryControllerCert || path == recoveryAgentCert {
			mode = 0644
		}
		if err := writeRuntimeFile("/"+path, source.files[path], mode, true); err != nil {
			return err
		}
	}
	return writeRuntimeFile("/etc/bbhyper-agent/controller-ca.crt", source.files[recoveryControllerCert], 0644, true)
}

func runManagementRecoverySystemctl(ctx context.Context, args ...string) error {
	command := exec.CommandContext(ctx, "/usr/bin/systemctl", args...)
	if output, err := command.CombinedOutput(); err != nil {
		return fmt.Errorf("systemctl %s during management recovery: %w: %s", args[0], err, bytes.TrimSpace(output))
	}
	return nil
}

func startRecoveredManagement(ctx context.Context) error {
	for _, unit := range []string{"bbh-agent.service", "bbh-manager.service", "bbh-web.service"} {
		if err := runManagementRecoverySystemctl(ctx, "start", unit); err != nil {
			return err
		}
	}
	wait, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	client := &http.Client{Timeout: 2 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for {
		if recoveredManagementReady(wait, client) {
			return nil
		}
		select {
		case <-wait.Done():
			return errors.New("the archive was restored but the native management API did not become ready; repeat recovery after inspecting bbh-manager.service")
		case <-tick.C:
		}
	}
}

func recoveredManagementReady(ctx context.Context, client *http.Client) bool {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1:8080/api/v1/session", nil)
	if err != nil {
		return false
	}
	response, err := client.Do(request)
	if err != nil {
		return false
	}
	defer response.Body.Close()
	var result struct {
		SetupRequired *bool `json:"setupRequired"`
	}
	return response.StatusCode == http.StatusOK && json.NewDecoder(io.LimitReader(response.Body, 4096)).Decode(&result) == nil &&
		result.SetupRequired != nil && !*result.SetupRequired
}
