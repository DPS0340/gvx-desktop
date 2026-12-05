package ui

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/ironpark/ggui"
	"github.com/ironpark/gvx-desktop/internal/helmchart"
	"github.com/ironpark/gvx-desktop/internal/kubeapi"
	"github.com/ironpark/gvx-desktop/internal/sandbox"
)

func helmJobTestPod(job string, st kubeapi.ContainerStatus, phase string) kubeapi.Pod {
	st.Name = "helm"
	return kubeapi.Pod{
		Metadata: kubeapi.Meta{Namespace: "kube-system", Name: job + "-abcde", Owners: []kubeapi.OwnerRef{{Kind: kubeapi.KindJob, Name: job, Controller: true}}},
		Spec:     kubeapi.PodSpec{Containers: []kubeapi.Container{{Name: "helm"}}},
		Status:   kubeapi.PodStatus{Phase: phase, Containers: []kubeapi.ContainerStatus{st}},
	}
}

// A release whose install keeps failing says so, with how often it has
// tried, and is not "installing" for ever.
func TestHelmProgress(t *testing.T) {
	SetLanguage(LangEnglish)
	t.Cleanup(func() { SetLanguage(LangEnglish) })
	rel := kubeapi.HelmRelease{Name: "platform", Namespace: "default", ChartNamespace: "kube-system", Status: "installing", JobName: "helm-install-platform", ManagedByK3s: true}
	crash := kubeapi.ContainerStatus{Restarts: 6,
		State: kubeapi.ContainerState{Waiting: &kubeapi.Waiting{Reason: "CrashLoopBackOff"}},
		Last:  kubeapi.ContainerState{Terminated: &kubeapi.Terminated{ExitCode: 1}}}
	running := kubeapi.ContainerStatus{State: kubeapi.ContainerState{Running: &kubeapi.Running{}}}
	again := kubeapi.ContainerStatus{Restarts: 2, State: kubeapi.ContainerState{Running: &kubeapi.Running{}}}
	creating := kubeapi.ContainerStatus{State: kubeapi.ContainerState{Waiting: &kubeapi.Waiting{Reason: "ContainerCreating"}}}
	done := kubeapi.ContainerStatus{State: kubeapi.ContainerState{Terminated: &kubeapi.Terminated{ExitCode: 0}}}
	other := helmJobTestPod("helm-install-other", crash, "Running")
	cases := []struct {
		name    string
		rel     kubeapi.HelmRelease
		pods    []kubeapi.Pod
		stage   int
		attempt int
		text    string
		busy    bool
	}{
		{"no pod yet", rel, []kubeapi.Pod{other}, helmWaiting, 0, "installing", true},
		{"pod starting", rel, []kubeapi.Pod{helmJobTestPod(rel.JobName, creating, "Pending")}, helmStarting, 1, "installing", true},
		{"helm runs", rel, []kubeapi.Pod{helmJobTestPod(rel.JobName, running, "Running")}, helmRunning, 1, "installing", true},
		{"helm runs again", rel, []kubeapi.Pod{helmJobTestPod(rel.JobName, again, "Running")}, helmRunning, 3, "installing", true},
		{"helm keeps failing", rel, []kubeapi.Pod{other, helmJobTestPod(rel.JobName, crash, "Running")}, helmRetrying, 6, "failing · 6 tries", false},
		{"helm ended", rel, []kubeapi.Pod{helmJobTestPod(rel.JobName, done, "Succeeded")}, helmDone, 1, "installing", true},
		{"deployed, its pod gone", kubeapi.HelmRelease{Name: "redis", Status: "deployed", Revision: 2, JobName: "helm-install-redis", ChartNamespace: "kube-system", ManagedByK3s: true}, nil, helmDone, 0, "deployed", false},
		{"of the helm CLI", kubeapi.HelmRelease{Name: "cli", Status: "deployed", Revision: 1}, nil, helmDone, 0, "deployed", false},
		{"uninstalling", kubeapi.HelmRelease{Name: "old", Status: "uninstalling", ManagedByK3s: true}, nil, helmRemoving, 0, "uninstalling", true},
	}
	for _, c := range cases {
		pr := helmProgressOf(c.rel, c.pods)
		if pr.Stage != c.stage || pr.Attempt != c.attempt {
			t.Errorf("%s: stage %d, attempt %d; want %d, %d", c.name, pr.Stage, pr.Attempt, c.stage, c.attempt)
		}
		if got := helmStatusText(c.rel, pr); got != c.text {
			t.Errorf("%s: says %q, want %q", c.name, got, c.text)
		}
		if got := helmChanging(c.rel, pr); got != c.busy {
			t.Errorf("%s: changing %v, want %v", c.name, got, c.busy)
		}
	}
	// An upgrade that is on says it upgrades.
	up := kubeapi.HelmRelease{Name: "redis", Status: "deployed", Revision: 2, JobName: "helm-install-redis", ChartNamespace: "kube-system", ManagedByK3s: true}
	if got := helmStatusText(up, helmProgressOf(up, []kubeapi.Pod{helmJobTestPod(up.JobName, running, "Running")})); got != "upgrading" {
		t.Errorf("an upgrade says %q", got)
	}
}

// What helm wrote is read for why it failed: a cluster too old for the
// chart's resource definitions is told as that.
func TestHelmProblem(t *testing.T) {
	cel := []string{
		"+ helm_v3 install --namespace default --version 1.0.0 platform platform/platform-suite",
		"Error: INSTALLATION FAILED: failed to install CRD crds/gateway-crds.yaml: 2 errors occurred:",
		`	* CustomResourceDefinition.apiextensions.k8s.io "xroutes.gateway.example.io" is invalid: spec.validation.openAPIV3Schema.properties[spec].x-kubernetes-validations[0].rule: Invalid value: "format.dns1123Label().validate(self)": compilation failed: ERROR: <input>:1:1: undeclared reference to 'format' (in container '')`,
		`	* customresourcedefinitions.apiextensions.k8s.io "routes.gateway.example.io" already exists`,
	}
	if p := helmProblemOf(cel); !p.OldKube || p.Needs != "1.32" || p.Error == "" {
		t.Errorf("the CEL format library: %+v", p)
	}
	kube := []string{"Error: INSTALLATION FAILED: chart requires kubeVersion: >=1.33.0-0 which is incompatible with Kubernetes v1.31.4+k3s1"}
	if p := helmProblemOf(kube); !p.OldKube || p.Needs != "1.33.0-0" {
		t.Errorf("the chart's kubeVersion: %+v", p)
	}
	plain := []string{"Error: an earlier one", "+ helm_v3 install x", "Error: INSTALLATION FAILED: cannot re-use a name that is still in use"}
	if p := helmProblemOf(plain); p.OldKube || p.Error != "INSTALLATION FAILED: cannot re-use a name that is still in use" {
		t.Errorf("another failure: %+v", p)
	}
	if p := helmProblemOf([]string{"+ helm repo update", "Update Complete."}); p.Error != "" || p.OldKube || p.Says != "" {
		t.Errorf("no failure: %+v", p)
	}
}

// A chart that will not render without a value says which: the value is
// read from its words, and from helm's of a chart's schema.
func TestHelmProblemNamesTheValuesAChartNeeds(t *testing.T) {
	missing := func(lines ...string) (string, []string) {
		p := helmProblemOf(lines)
		return p.Says, p.Missing
	}
	says, need := missing("+ helm_v3 install --namespace default suite suite/suite",
		"Error: INSTALLATION FAILED: execution error at (suite/charts/issuer/templates/configmap.yaml:21:8): You must provide an email to associate with your TLS certificates. Please set issuer.email")
	if says != "You must provide an email to associate with your TLS certificates. Please set issuer.email" || !slices.Equal(need, []string{"issuer.email"}) {
		t.Errorf("a required value: %q, %v", says, need)
	}
	for _, c := range []struct {
		line string
		want []string
	}{
		{"Error: INSTALLATION FAILED: execution error at (a/templates/x.yaml:3:5): A valid .Values.auth.password entry required!", []string{"auth.password"}},
		{"Error: UPGRADE FAILED: execution error at (a/templates/NOTES.txt:9:4): PASSWORDS ERROR: specify them with --set auth.rootPassword=$PW --set-string auth.replica.password=$PW2", []string{"auth.rootPassword", "auth.replica.password"}},
		{"Error: INSTALLATION FAILED: execution error at (a/templates/x.yaml:1:2): Please provide the value for `global.hosts.domain`.", []string{"global.hosts.domain"}},
		// Words that name no value name none.
		{"Error: INSTALLATION FAILED: execution error at (a/templates/x.yaml:1:2): Please set a password, e.g. a long one.", nil},
		{"Error: INSTALLATION FAILED: cannot re-use a name that is still in use", nil},
	} {
		if _, got := missing(c.line); !slices.Equal(got, c.want) {
			t.Errorf("%s:\n got %v, want %v", c.line, got, c.want)
		}
	}
	says, need = missing("Error: INSTALLATION FAILED: values don't meet the specifications of the schema(s) in the following chart(s):",
		"suite:", "- (root): domain is required", "- service: port is required", "- replicas: Invalid type. Expected: integer, given: string")
	if !slices.Equal(need, []string{"domain", "service.port"}) || !strings.Contains(says, "replicas: Invalid type") {
		t.Errorf("a schema, as helm said it: %q, %v", says, need)
	}
	_, need = missing("Error: INSTALLATION FAILED: values don't meet the specifications of the schema(s) in the following chart(s):",
		"suite:", "- at '': missing property 'domain'", "- at '/service/main': missing properties 'port', 'name'")
	if !slices.Equal(need, []string{"domain", "service.main.port", "service.main.name"}) {
		t.Errorf("a schema, as helm says it now: %v", need)
	}
}

// A release opens its details in the sheet: on its install while that
// is on, and with what its install wrote read as a problem.
func TestAHelmReleaseOpensItsDetails(t *testing.T) {
	m, p, _ := kubeModel(t, true)
	m.Offline = true
	failing := kubeapi.HelmRelease{Name: "platform", Namespace: "default", ChartNamespace: "kube-system", Chart: "platform-suite", Version: "1.0.0",
		Status: "installing", JobName: "helm-install-platform", ManagedByK3s: true}
	ok := kubeapi.HelmRelease{Name: "redis", Namespace: "shop", ChartNamespace: "kube-system", Chart: "redis", Version: "20.6.1", Status: "deployed", Revision: 2, ManagedByK3s: true}
	m.HelmReleases.Set(Listing[kubeapi.HelmRelease]{Loaded: true, Items: []kubeapi.HelmRelease{ok, failing}})
	m.Pods.Set(Listing[kubeapi.Pod]{Loaded: true, Items: []kubeapi.Pod{helmJobTestPod(failing.JobName, kubeapi.ContainerStatus{Restarts: 3,
		State: kubeapi.ContainerState{Waiting: &kubeapi.Waiting{Reason: "CrashLoopBackOff"}},
		Last:  kubeapi.ContainerState{Terminated: &kubeapi.Terminated{ExitCode: 1}}}, "Running")}})
	m.Go(PageHelm)
	frames(p)
	if !shows(p, "failing · 3 tries") {
		t.Fatal("the list does not say the install fails")
	}

	m.OpenHelmRelease(ok)
	m.HelmDetail.Set(HelmDetailState{Key: ok.Key(), Loaded: true, Detail: kubeapi.HelmDetail{Found: true, Name: "redis", Namespace: "shop", Revision: 2,
		Status: "deployed", Description: "Upgrade complete", Chart: "redis", ChartVersion: "20.6.1", AppVersion: "7.4.1",
		Resources: []kubeapi.HelmResource{{Kind: "Service", Namespace: "shop", Name: "redis-master"}, {Kind: "StatefulSet", Namespace: "shop", Name: "redis-master"}}}})
	frames(p)
	if m.HelmTab.Get() != HelmTabOverview || !m.helmOpen() {
		t.Fatalf("a deployed release opens on tab %d, open %v", m.HelmTab.Get(), m.helmOpen())
	}
	for _, want := range []string{"Upgrade complete", "7.4.1", "1 Service · 1 StatefulSet"} {
		if !shows(p, want) {
			t.Errorf("the overview does not show %q", want)
		}
	}

	m.OpenHelmRelease(failing)
	if m.HelmTab.Get() != HelmTabInstall || m.SheetHeight.Get() < helmInstallHeight {
		t.Fatalf("a failing install opens on tab %d, %v tall", m.HelmTab.Get(), m.SheetHeight.Get())
	}
	m.HelmLog.Set(ContainerLogs{ID: failing.Key(), Loaded: true, Lines: podLogLines([]kubeapi.LogLine{
		{Text: "Error: INSTALLATION FAILED: failed to install CRD crds/gateway-crds.yaml: 1 error occurred:"},
		{Text: `	* CustomResourceDefinition "x" is invalid: x-kubernetes-validations[0].rule: compilation failed: undeclared reference to 'format'`},
	})})
	frames(p)
	for _, want := range []string{"This chart needs a newer Kubernetes", "helm install runs"} {
		if !shows(p, want) {
			t.Errorf("the install does not show %q", want)
		}
	}

	// The release goes: so do its details.
	m.HelmReleases.Set(Listing[kubeapi.HelmRelease]{Loaded: true, Items: []kubeapi.HelmRelease{ok}})
	frames(p)
	if m.helmOpen() {
		t.Error("the details of a release that is gone stay open")
	}
	m.CloseHelmRelease()
}

// An install whose chart asks for a value says which, and opens the
// release's values with it in them to fill in.
func TestAHelmInstallAsksForTheValueItsChartNeeds(t *testing.T) {
	m, p, _ := kubeModel(t, true)
	m.Offline = true
	rel := kubeapi.HelmRelease{Name: "suite", Namespace: "default", ChartNamespace: "kube-system", Chart: "suite", Version: "1.0.0",
		Status: "installing", JobName: "helm-install-suite", ManagedByK3s: true, ValuesContent: "global:\n  edition: ce\n"}
	m.HelmReleases.Set(Listing[kubeapi.HelmRelease]{Loaded: true, Items: []kubeapi.HelmRelease{rel}})
	backoff := kubeapi.ContainerStatus{Restarts: 2, State: kubeapi.ContainerState{Waiting: &kubeapi.Waiting{Reason: "CrashLoopBackOff"}}}
	m.Pods.Set(Listing[kubeapi.Pod]{Loaded: true, Items: []kubeapi.Pod{helmJobTestPod(rel.JobName, backoff, "Running")}})
	m.OpenHelmRelease(rel)
	m.HelmLog.Set(ContainerLogs{ID: rel.Key(), Loaded: true, Lines: []sandbox.LogLine{
		{Seq: 1, Text: "+ helm_v3 install --namespace default suite suite/suite"},
		{Seq: 2, Text: "Error: INSTALLATION FAILED: execution error at (suite/charts/issuer/templates/configmap.yaml:21:8): You must provide an email. Please set issuer.email"},
	}})
	p.Frame()
	text := p.Semantics().String()
	if !strings.Contains(text, "The chart needs a value: issuer.email") || !strings.Contains(text, "You must provide an email.") || !strings.Contains(text, "Nothing is installed yet.") {
		t.Fatalf("the install should say what the chart needs:\n%s", text)
	}
	p.Tap("Edit values…")
	p.Frame()
	if !ggui.Peek(m.HelmInstallOpen) || !ggui.Peek(m.HelmEditingExisting) {
		t.Fatalf("Edit values should open the release's settings")
	}
	if got, want := ggui.Peek(m.HelmValues), "global:\n  edition: ce\nissuer:\n  email: \"\"\n"; got != want {
		t.Errorf("the values should have what the chart needs to fill in: %q, want %q", got, want)
	}
	if !strings.Contains(p.Semantics().String(), "Added to the values for you to fill in: issuer.email") {
		t.Errorf("the settings should say what was added:\n%s", p.Semantics())
	}
	// Opening the settings another way says nothing was added.
	m.OpenHelmUpgrade(rel)
	if ggui.Peek(m.HelmValuesNote) != "" || ggui.Peek(m.HelmValues) != rel.ValuesContent {
		t.Errorf("the settings of a release open with its own values")
	}
}

// A release that was just asked for shows its install as soon as the
// cluster lists it, while its page still shows.
func TestANewHelmReleaseShowsItsInstall(t *testing.T) {
	m, p, _ := kubeModel(t, true)
	m.Offline = true
	m.Go(PageHelm)
	rel := kubeapi.HelmRelease{Name: "suite", Namespace: "default", ChartNamespace: "kube-system", Chart: "suite", Status: "installing",
		JobName: "helm-install-suite", ManagedByK3s: true}
	m.helmOpenWhenListed = rel.Key()
	// Not listed yet: nothing opens, and it is still waited for.
	m.openListedHelm()
	if ggui.Peek(m.HelmOpen) != "" || m.helmOpenWhenListed == "" {
		t.Fatalf("a release that is not listed yet should be waited for")
	}
	m.HelmReleases.Set(Listing[kubeapi.HelmRelease]{Loaded: true, Items: []kubeapi.HelmRelease{rel}})
	m.openListedHelm()
	p.Frame()
	if ggui.Peek(m.HelmOpen) != rel.Key() || ggui.Peek(m.HelmTab) != HelmTabInstall || m.helmOpenWhenListed != "" {
		t.Errorf("the release's install should show: open %q, tab %d", ggui.Peek(m.HelmOpen), ggui.Peek(m.HelmTab))
	}
	// On another page it is left alone.
	m.CloseHelmRelease()
	m.Go(PageSettings)
	m.helmOpenWhenListed = rel.Key()
	m.openListedHelm()
	if ggui.Peek(m.HelmOpen) != "" || ggui.Peek(m.Page) != PageSettings {
		t.Errorf("a release should not take the user back to its page")
	}
}

// Installing renders the chart with the values first: what helm would
// fail with shows in the dialog, with the value it names a step from the
// values, and nothing is installed until the chart renders.
func TestInstallingAHelmChartChecksItFirst(t *testing.T) {
	m, p, _ := kubeModel(t, true)
	m.Offline = true
	m.Go(PageHelm)
	var asked []helmchart.Release
	var from helmchart.Source
	refuse, fail := "", error(nil)
	m.helmCheck = func(_ context.Context, src helmchart.Source, rel helmchart.Release) (string, error) {
		asked, from = append(asked, rel), src
		return refuse, fail
	}
	m.OpenHelmInstall()
	m.HelmSettingsStep()
	m.HelmReleaseName.Set("suite")
	m.HelmChartName.Set("suite")
	m.HelmChartRepo.Set("https://charts.example.com")
	m.HelmChartVersion.Set("1.2.3")
	m.HelmValues.Set("global:\n  edition: ce\n")
	p.Frame()

	refuse = "execution error at (suite/charts/issuer/templates/issuer.yaml:7:12): You must provide an email. Please set issuer.email"
	m.SubmitHelmInstall()
	settle(t, p, func() bool { return ggui.Peek(m.HelmCheckErr) != "" }, "the chart to be rendered")
	if !ggui.Peek(m.HelmInstallOpen) || ggui.Peek(m.HelmInstallBusy) || m.helmOpenWhenListed != "" {
		t.Fatalf("a chart that would fail should not be installed")
	}
	if from != (helmchart.Source{Repo: "https://charts.example.com", Chart: "suite", Version: "1.2.3"}) ||
		len(asked) != 1 || asked[0].Name != "suite" || asked[0].Values != "global:\n  edition: ce\n" || asked[0].Upgrade {
		t.Errorf("the chart was rendered from %+v as %+v", from, asked)
	}
	text := p.Semantics().String()
	if !strings.Contains(text, "The chart needs a value: issuer.email") || !strings.Contains(text, "You must provide an email.") || !strings.Contains(text, "Nothing was installed.") {
		t.Fatalf("the dialog should say what the chart needs:\n%s", text)
	}
	// The value is a step from the values, to fill in.
	p.Tap("Add to values")
	p.Frame()
	if got, want := ggui.Peek(m.HelmValues), "global:\n  edition: ce\nissuer:\n  email: \"\"\n"; got != want || ggui.Peek(m.HelmCheckErr) != "" {
		t.Errorf("the values should have what the chart needs: %q, want %q", got, want)
	}
	if !strings.Contains(p.Semantics().String(), "Added to the values for you to fill in: issuer.email") {
		t.Errorf("the dialog should say what was added:\n%s", p.Semantics())
	}

	// What is refused may be installed all the same: the cluster's helm
	// has the last word, and the chart is not rendered again.
	m.SubmitHelmInstall()
	settle(t, p, func() bool { return ggui.Peek(m.HelmCheckErr) != "" }, "the chart to be rendered again")
	p.Tap("Continue anyway")
	settle(t, p, func() bool { return !ggui.Peek(m.HelmInstallOpen) }, "the install to go on")
	if len(asked) != 2 {
		t.Errorf("going on anyway should not render the chart again: %d times", len(asked))
	}

	// A chart that renders is installed, and its install shows once it
	// is listed.
	m.OpenHelmInstall()
	m.HelmSettingsStep()
	m.HelmReleaseName.Set("suite")
	m.HelmChartName.Set("suite")
	refuse = ""
	m.SubmitHelmInstall()
	settle(t, p, func() bool { return !ggui.Peek(m.HelmInstallOpen) }, "the chart to be installed")
	if m.helmOpenWhenListed != "default/suite" || ggui.Peek(m.HelmCheckErr) != "" {
		t.Errorf("a chart that renders should be installed: waits for %q", m.helmOpenWhenListed)
	}

	// One that cannot be fetched from here is left to the cluster's helm.
	m.OpenHelmInstall()
	m.HelmSettingsStep()
	m.HelmReleaseName.Set("suite")
	m.HelmChartName.Set("suite")
	fail = errors.New("the repository asks who reads it")
	m.SubmitHelmInstall()
	settle(t, p, func() bool { return !ggui.Peek(m.HelmInstallOpen) }, "a chart that is not checked to be installed")
	fail = nil

	// A release that is changed is rendered as an upgrade, and what it
	// is not installable with is told as what helm tells.
	rel := kubeapi.HelmRelease{Name: "suite", Namespace: "default", ChartNamespace: "kube-system", Chart: "suite", Repo: "https://charts.example.com", ManagedByK3s: true}
	m.OpenHelmUpgrade(rel)
	refuse = "chart requires kubeVersion: >=1.34.0-0 which is incompatible with Kubernetes v1.33.1"
	m.SubmitHelmInstall()
	settle(t, p, func() bool { return ggui.Peek(m.HelmCheckErr) != "" }, "the upgrade to be rendered")
	if last := asked[len(asked)-1]; !last.Upgrade {
		t.Errorf("a release that is changed should be rendered as an upgrade: %+v", last)
	}
	if !strings.Contains(p.Semantics().String(), "This chart needs a newer Kubernetes") {
		t.Errorf("a cluster too old for the chart should be told as that:\n%s", p.Semantics())
	}
	// Opening the dialog again forgets what was refused.
	m.OpenHelmInstall()
	if ggui.Peek(m.HelmCheckErr) != "" {
		t.Errorf("the dialog should open with nothing refused")
	}
}
