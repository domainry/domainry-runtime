package runtimehost_test

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"golang.org/x/mod/modfile"
)

func TestProjectMainCompilesUsingOnlyGeneratedCompositionAndRuntimehost(t *testing.T) {
	repositoryRoot := externalProjectRepositoryRoot(t)
	externalRoot := t.TempDir()
	candidate := writePinnedExternalProjectGoMod(
		t,
		repositoryRoot,
		externalRoot,
		"example.com/domainry-project",
		map[string]string{
			"github.com/domainry/domainry-connectors": "v0.1.30",
		},
	)

	compositionDir := filepath.Join(externalRoot, "generated", "composition")
	if err := os.MkdirAll(compositionDir, 0o700); err != nil {
		t.Fatal(err)
	}
	compositionSource := []byte(`package composition

import (
	"context"
	agentmodule "github.com/domainry/domainry-agent/module"
	"github.com/domainry/domainry-connector-sdk"
	connectorscatalog "github.com/domainry/domainry-connectors/catalog"
	dataexchangemodule "github.com/domainry/domainry-data-exchange/module"
	identitymodule "github.com/domainry/domainry-identity/module"
	integrationmodule "github.com/domainry/domainry-integration/module"
	monitoringsdk "github.com/domainry/domainry-monitoring-sdk"
	monitoringcontract "github.com/domainry/domainry-monitoring-sdk/contract"
	monitoringmodulehost "github.com/domainry/domainry-monitoring-sdk/modulehost"
	notificationmodule "github.com/domainry/domainry-notification/module"
	reportmodule "github.com/domainry/domainry-report/module"
	schedulermodule "github.com/domainry/domainry-scheduler/module"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	"github.com/domainry/domainry-runtime/pkg/runtimehost"
)

func RuntimeOptions(runtimeVersion string) runtimehost.Options {
	return runtimehost.Options{
		Identity: runtimehost.BuildIdentity{
			RuntimeVersion: runtimeVersion,
			RuntimeextContractVersion: runtimeext.ContractVersion,
			ConnectorContractVersion: connector.ContractVersion,
		},
		IdentityFactory: identitymodule.NewFactory(identitymodule.OptionsFromEnvironment()),
		IntegrationFactory: newIntegrationFactory(),
		ReportFactory: reportmodule.NewFactory(),
		NotificationFactory: notificationmodule.NewFactory(notificationmodule.OptionsFromEnvironment()),
		MonitoringFactory: generatedMonitoringFactory{},
		SchedulerFactory: schedulermodule.NewFactory(schedulermodule.OptionsFromEnvironment()),
		DataExchangeFactory: dataexchangemodule.NewFactory(dataexchangemodule.Options{}),
		AgentFactory: newAgentFactory(),
	}
}

type generatedMonitoringFactory struct{}

func (generatedMonitoringFactory) Open(context.Context, monitoringsdk.ApplicationRef) (monitoringsdk.Binding, error) {
	return generatedMonitoringBinding{}, nil
}

func (generatedMonitoringFactory) OpenModule(context.Context, monitoringsdk.ApplicationRef, monitoringmodulehost.Host) (monitoringsdk.Binding, error) {
	return generatedMonitoringBinding{}, nil
}

type generatedMonitoringBinding struct{}

func (generatedMonitoringBinding) Descriptor() monitoringsdk.Descriptor {
	return monitoringsdk.Descriptor{ProtocolVersion: monitoringsdk.ProtocolVersionV2, Mode: monitoringsdk.DeploymentModeModule, Capabilities: []string{monitoringsdk.CapabilitySnapshot}}
}

func (generatedMonitoringBinding) Snapshot(context.Context) (monitoringcontract.ObservationEnvelope, error) {
	return monitoringcontract.ObservationEnvelope{}, nil
}

func (generatedMonitoringBinding) ResolveTraceDetail(context.Context, monitoringcontract.TraceDetailRequest, monitoringcontract.TraceDetailPrincipal) (monitoringcontract.TraceDetail, error) {
	return monitoringcontract.TraceDetail{}, nil
}

func (generatedMonitoringBinding) ExecuteControl(context.Context, monitoringcontract.ControlRequest, monitoringcontract.ControlPrincipal, string) (monitoringcontract.ControlReceipt, error) {
	return monitoringcontract.ControlReceipt{}, nil
}

func (generatedMonitoringBinding) Close(context.Context) error { return nil }

func newIntegrationFactory() *integrationmodule.Factory {
	options := integrationmodule.OptionsFromEnvironment()
	options.ConnectorCatalog = connectorscatalog.Definitions
	return integrationmodule.NewFactory(options)
}

func newAgentFactory() *agentmodule.Factory {
	return agentmodule.NewFactory(agentmodule.OptionsFromEnvironment())
}
`)
	if err := os.WriteFile(filepath.Join(compositionDir, "extensions.gen.go"), compositionSource, 0o600); err != nil {
		t.Fatal(err)
	}
	writeExternalProjectMain(t, externalRoot, "example.com/domainry-project/generated/composition")
	compileExternalProject(t, repositoryRoot, externalRoot, candidate, "external Module project")
}

func TestProjectMainCompilesUsingSaaSFactoryWithoutIdentityModule(t *testing.T) {
	repositoryRoot := externalProjectRepositoryRoot(t)
	externalRoot := t.TempDir()
	candidate := writePinnedExternalProjectGoMod(
		t,
		repositoryRoot,
		externalRoot,
		"example.com/domainry-saas-project",
	)

	compositionDir := filepath.Join(externalRoot, "generated", "composition")
	if err := os.MkdirAll(compositionDir, 0o700); err != nil {
		t.Fatal(err)
	}
	compositionSource := []byte(`package composition

import (
	"context"
	agentmodule "github.com/domainry/domainry-agent/module"
	"github.com/domainry/domainry-connector-sdk"
	dataexchangemodule "github.com/domainry/domainry-data-exchange/module"
	identityremote "github.com/domainry/domainry-identity-sdk/remote"
	integrationremote "github.com/domainry/domainry-integration-sdk/remote"
	integrationmodule "github.com/domainry/domainry-integration/module"
	monitoringsdk "github.com/domainry/domainry-monitoring-sdk"
	monitoringcontract "github.com/domainry/domainry-monitoring-sdk/contract"
	monitoringmodulehost "github.com/domainry/domainry-monitoring-sdk/modulehost"
	notificationremote "github.com/domainry/domainry-notification-sdk/remote"
	notificationmodule "github.com/domainry/domainry-notification/module"
	reportmodule "github.com/domainry/domainry-report/module"
	schedulermodule "github.com/domainry/domainry-scheduler/module"
	schedulerhttp "github.com/domainry/domainry-scheduler-sdk/saashost/httptransport"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	"github.com/domainry/domainry-runtime/pkg/runtimehost"
)

func RuntimeOptions(runtimeVersion string) runtimehost.Options {
	return runtimehost.Options{
		Identity: runtimehost.BuildIdentity{
			RuntimeVersion: runtimeVersion,
			RuntimeextContractVersion: runtimeext.ContractVersion,
			ConnectorContractVersion: connector.ContractVersion,
		},
		IdentityFactory: identityremote.NewFactory(identityremote.ConfigFromEnvironment()),
		IntegrationFactory: integrationmodule.NewSaaSFactory(integrationremote.NewFactory(integrationremote.Options{})),
		ReportFactory: reportmodule.NewFactory(),
		NotificationFactory: notificationmodule.NewSaaSFactory(notificationremote.NewFactory(notificationremote.ConfigFromEnvironment())),
		MonitoringFactory: generatedMonitoringFactory{},
		SchedulerFactory: schedulermodule.NewHTTPSaaSFactory(schedulerhttp.ConfigFromEnvironment()),
		DataExchangeFactory: dataexchangemodule.NewSaaSFactory(nil),
		AgentFactory: agentmodule.NewSaaSFactory(agentmodule.SaaSOptionsFromEnvironment()),
	}
}

type generatedMonitoringFactory struct{}

func (generatedMonitoringFactory) Open(context.Context, monitoringsdk.ApplicationRef) (monitoringsdk.Binding, error) {
	return generatedMonitoringBinding{}, nil
}

func (generatedMonitoringFactory) OpenModule(context.Context, monitoringsdk.ApplicationRef, monitoringmodulehost.Host) (monitoringsdk.Binding, error) {
	return generatedMonitoringBinding{}, nil
}

type generatedMonitoringBinding struct{}

func (generatedMonitoringBinding) Descriptor() monitoringsdk.Descriptor {
	return monitoringsdk.Descriptor{ProtocolVersion: monitoringsdk.ProtocolVersionV2, Mode: monitoringsdk.DeploymentModeModule, Capabilities: []string{monitoringsdk.CapabilitySnapshot}}
}

func (generatedMonitoringBinding) Snapshot(context.Context) (monitoringcontract.ObservationEnvelope, error) {
	return monitoringcontract.ObservationEnvelope{}, nil
}

func (generatedMonitoringBinding) ResolveTraceDetail(context.Context, monitoringcontract.TraceDetailRequest, monitoringcontract.TraceDetailPrincipal) (monitoringcontract.TraceDetail, error) {
	return monitoringcontract.TraceDetail{}, nil
}

func (generatedMonitoringBinding) ExecuteControl(context.Context, monitoringcontract.ControlRequest, monitoringcontract.ControlPrincipal, string) (monitoringcontract.ControlReceipt, error) {
	return monitoringcontract.ControlReceipt{}, nil
}

func (generatedMonitoringBinding) Close(context.Context) error { return nil }
`)
	if err := os.WriteFile(filepath.Join(compositionDir, "extensions.gen.go"), compositionSource, 0o600); err != nil {
		t.Fatal(err)
	}
	writeExternalProjectMain(t, externalRoot, "example.com/domainry-saas-project/generated/composition")
	compileExternalProject(t, repositoryRoot, externalRoot, candidate, "external supported-SaaS project")
}

func TestDevelopmentHTTPExternalProject(t *testing.T) {
	const consumer = "example.com/purchase"
	root, project := externalProjectRepositoryRoot(t), t.TempDir()
	candidate := writePinnedExternalProjectGoMod(t, root, project, consumer)
	for _, name := range []string{"purchase_test.go", "ledger_test.go", "catalog_test.go", "directory_test.go", "identity_reference_test.go", "reference_export_test.go"} {
		source, err := os.ReadFile(filepath.Join("testdata", "consumer", name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(project, name), source, 0600); err != nil {
			t.Fatal(err)
		}
	}
	output := compileExternalProject(t, root, project, candidate, "external purchase project")
	required := map[string]bool{"TestPurchaseReopen": true, "TestProjectActionCondition": true, "TestHostShutdown/success": true,
		"TestHostShutdown/callback": true, "TestHostShutdown/mount": true, "TestLedgerBalanceLimit": true,
		"TestProjectCatalogIsolation": true, "TestProjectAssigneeDirectory": true, "TestProjectIdentityReference": true,
		"TestProjectReferenceLabels": true}
	for line := range bytes.Lines(output) {
		var event struct{ Action, Package, Test string }
		if json.Unmarshal(line, &event) == nil && event.Action == "pass" && event.Package == consumer {
			delete(required, event.Test)
		}
	}
	for test := range required {
		t.Errorf("missing %s pass in %s", test, consumer)
	}
}

func externalProjectRepositoryRoot(t *testing.T) string {
	t.Helper()
	_, currentFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("resolve current file")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(currentFile), "..", ".."))
}

func writePinnedExternalProjectGoMod(t *testing.T, repositoryRoot, externalRoot, modulePath string, additionalModules ...map[string]string) packagedRuntime {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(repositoryRoot, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	pinned, err := modfile.Parse(filepath.Join(repositoryRoot, "go.mod"), raw, nil)
	if err != nil {
		t.Fatal(err)
	}
	generated := new(modfile.File)
	if err := generated.AddModuleStmt(modulePath); err != nil {
		t.Fatal(err)
	}
	if err := generated.AddGoStmt("1.26.0"); err != nil {
		t.Fatal(err)
	}
	candidate := packageRuntime(t, repositoryRoot, raw)
	if err := generated.AddRequire(runtimeModulePath, candidate.Version); err != nil {
		t.Fatal(err)
	}
	for _, requirement := range pinned.Require {
		if requirement.Indirect || requirement.Mod.Path == "github.com/domainry/domainry-runtime" || !strings.HasPrefix(requirement.Mod.Path, "github.com/domainry/") {
			continue
		}
		if err := generated.AddRequire(requirement.Mod.Path, requirement.Mod.Version); err != nil {
			t.Fatal(err)
		}
	}
	// Test consumers use the same published dependency versions as Runtime.
	for _, modules := range additionalModules {
		for path, version := range modules {
			if err := generated.AddRequire(path, version); err != nil {
				t.Fatal(err)
			}
		}
	}
	formatted, err := generated.Format()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(externalRoot, "go.mod"), formatted, 0o600); err != nil {
		t.Fatal(err)
	}
	// Seed the consumer with the Runtime-reviewed checksums so readonly mode
	// proves the pinned graph without asking the Go command to rewrite it.
	sums, err := os.ReadFile(filepath.Join(repositoryRoot, "go.sum"))
	if err != nil {
		t.Fatal(err)
	}
	sums = append(sums, []byte(runtimeModulePath+" "+candidate.Version+" "+candidate.Sum+"\n"+
		runtimeModulePath+" "+candidate.Version+"/go.mod "+candidate.GoModSum+"\n")...)
	if err := os.WriteFile(filepath.Join(externalRoot, "go.sum"), sums, 0o600); err != nil {
		t.Fatal(err)
	}
	return candidate
}

func writeExternalProjectMain(t *testing.T, externalRoot, compositionImport string) {
	t.Helper()
	mainDir := filepath.Join(externalRoot, "cmd", "runtime")
	if err := os.MkdirAll(mainDir, 0o700); err != nil {
		t.Fatal(err)
	}
	mainSource := []byte("package main\n\nimport (\n\t\"" + compositionImport + "\"\n\t\"github.com/domainry/domainry-runtime/pkg/runtimehost\"\n\t\"os\"\n)\n\nvar runtimeVersion = \"dev\"\n\nfunc main() {\n\tos.Exit(runtimehost.RunCommand(os.Args[1:], os.Stdout, os.Stderr, composition.RuntimeOptions(runtimeVersion)))\n}\n")
	if err := os.WriteFile(filepath.Join(mainDir, "main.go"), mainSource, 0o600); err != nil {
		t.Fatal(err)
	}
}

func compileExternalProject(t *testing.T, repositoryRoot, externalRoot string, candidate packagedRuntime, label string) []byte {
	t.Helper()
	runExternalGoCommand(t, externalRoot, label+" dependency normalization", "mod", "tidy")
	assertExternalProjectUsesPinnedDomainryModules(t, repositoryRoot, externalRoot, label)
	selected := runExternalGoCommand(t, externalRoot, label+" runtime version", "list", "-mod=readonly", "-m",
		"-f={{.Version}} {{.Sum}} {{if .Replace}}replaced{{end}}", runtimeModulePath)
	if strings.TrimSpace(string(selected)) != candidate.Version+" "+candidate.Sum {
		t.Fatalf("%s selected the wrong Runtime: %s", label, selected)
	}
	return runExternalGoCommand(t, externalRoot, label+" compile", "test", "-mod=readonly", "-count=1", "-json", "./...")
}

func assertExternalProjectUsesPinnedDomainryModules(t *testing.T, repositoryRoot, externalRoot, label string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(repositoryRoot, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	pinned, err := modfile.Parse(filepath.Join(repositoryRoot, "go.mod"), raw, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{}
	for _, requirement := range pinned.Require {
		if requirement.Mod.Path != "github.com/domainry/domainry-runtime" && strings.HasPrefix(requirement.Mod.Path, "github.com/domainry/") {
			want[requirement.Mod.Path] = requirement.Mod.Version
		}
	}
	output := runExternalGoCommand(t, externalRoot, label+" selected module graph", "list", "-mod=readonly", "-m", "-f={{.Path}}={{.Version}}", "all")
	selected := map[string]string{}
	for _, line := range strings.Split(string(output), "\n") {
		path, version, found := strings.Cut(strings.TrimSpace(line), "=")
		if found {
			selected[path] = version
		}
	}
	for path, version := range want {
		if selected[path] != version {
			t.Errorf("%s selected %s@%s, Runtime pins %s", label, path, selected[path], version)
		}
	}
}

func runExternalGoCommand(t *testing.T, externalRoot, label string, arguments ...string) []byte {
	t.Helper()
	command := exec.Command("go", arguments...)
	command.Dir = externalRoot
	command.Env = append(os.Environ(), "GOWORK=off")
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("%s failed: %v\n%s", label, err, output)
	}
	return output
}
