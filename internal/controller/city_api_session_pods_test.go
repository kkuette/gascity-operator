package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/utils/ptr"

	gascityv1alpha1 "github.com/gastownhall/gascity-operator/api/v1alpha1"
)

// The tests of spec.supervisor.api.admitSessionPods. The ones that must fail
// on origin/main before the controller changes build the field through JSON
// (admitCity), compare literal strings, and read stored objects through
// unstructured maps, so they compile on a tree whose Go type has no
// AdmitSessionPods field yet.

// admitCity sets spec.supervisor.api.admitSessionPods through JSON so the
// tests build on a tree that does not yet have the field (the old tree ignores
// the unknown key, which is what makes the assertions fail red).
func admitCity(t *testing.T, c *gascityv1alpha1.City, admit bool) *gascityv1alpha1.City {
	t.Helper()
	api := c.Spec.Supervisor.API
	if api == nil {
		api = &gascityv1alpha1.SupervisorAPISpec{}
	}
	raw, err := json.Marshal(api)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	m["admitSessionPods"] = admit
	raw, err = json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	var out gascityv1alpha1.SupervisorAPISpec
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	c.Spec.Supervisor.API = &out
	return c
}

const sessionPodsAPIURL = "http://example-city-api.example.svc:8372"

func sessionPodsCity(t *testing.T) *gascityv1alpha1.City {
	t.Helper()
	return admitCity(t, apiCity(), true)
}

// TestSupervisorAPIURL is added with the helper itself (after the red run): it
// does not compile on a tree that lacks SupervisorAPIURL.
func TestSupervisorAPIURL(t *testing.T) {
	c := gitCity("example", "example-city")
	if got := SupervisorAPIURL(c); got != sessionPodsAPIURL {
		t.Fatalf("SupervisorAPIURL = %q, want %q", got, sessionPodsAPIURL)
	}
	hostPort := strings.TrimPrefix(SupervisorAPIURL(c), "http://")
	if !strings.HasPrefix(SupervisorAPIURL(c), "http://") || strings.ContainsAny(hostPort, "/?#@") {
		t.Errorf("SupervisorAPIURL = %q carries more than scheme, one host and a port", SupervisorAPIURL(c))
	}
	if host := strings.TrimSuffix(hostPort, ":8372"); host != SupervisorAPIHosts(c)[2] {
		t.Errorf("SupervisorAPIURL host %q is not SupervisorAPIHosts(c)[2] = %q", host, SupervisorAPIHosts(c)[2])
	}
	other := gitCity("team-a", "other-city")
	if got, want := SupervisorAPIURL(other), "http://other-city-api.team-a.svc:8372"; got != want {
		t.Errorf("SupervisorAPIURL(other-city) = %q, want %q", got, want)
	}
}

func TestSupervisorAPISessionPodsEnv(t *testing.T) {
	c := sessionPodsCity(t)
	gc := stsOf(c).Spec.Template.Spec.Containers[0]

	var found []corev1.EnvVar
	for _, e := range gc.Env {
		switch e.Name {
		case "GC_K8S_API_URL":
			found = append(found, e)
		case "GC_REMOTE_STAGE_API_URL":
			t.Error("the operator must not set GC_REMOTE_STAGE_API_URL: gc sets it in session Pods")
		}
	}
	if len(found) != 1 {
		t.Fatalf("GC_K8S_API_URL appears %d times in the supervisor env, want once: %+v", len(found), gc.Env)
	}
	e := found[0]
	if e.Value != sessionPodsAPIURL || e.ValueFrom != nil {
		t.Fatalf("GC_K8S_API_URL = %+v, want the literal value %s", e, sessionPodsAPIURL)
	}
	// The host is SupervisorAPIHosts(c)[2], one of allowed_hosts, and the value
	// has nothing beyond scheme, host and port.
	hosts := SupervisorAPIHosts(c)
	hostPort := strings.TrimPrefix(e.Value, "http://")
	if !strings.HasPrefix(e.Value, "http://") || strings.ContainsAny(hostPort, "/?#@") {
		t.Errorf("GC_K8S_API_URL %q is not scheme, one host and a port", e.Value)
	}
	if host := strings.TrimSuffix(hostPort, ":8372"); host != hosts[2] || !strings.HasSuffix(hostPort, ":8372") {
		t.Errorf("GC_K8S_API_URL host %q, want SupervisorAPIHosts(c)[2] = %q with port 8372", hostPort, hosts[2])
	}
	// The field adds that one variable and nothing else: no token, no Secret, no
	// volume of its own.
	base := containerOf(stsOf(apiCity())).Env
	if len(gc.Env) != len(base)+1 || !reflect.DeepEqual(gc.Env[:len(base)], base) {
		t.Errorf("env is not the env without admitSessionPods plus one variable: base %d, got %d", len(base), len(gc.Env))
	}
	for _, v := range stsOf(c).Spec.Template.Spec.Volumes {
		if v.Secret != nil {
			t.Errorf("a Secret volume was added: %+v", v)
		}
	}

	// Another City and namespace get their own Service's address, in their own
	// allowed_hosts.
	other := admitCity(t, apiCity(), true)
	other.Namespace, other.Name = "team-a", "other-city"
	env := envMap(stsOf(other).Spec.Template.Spec.Containers[0].Env)
	if got := env["GC_K8S_API_URL"].Value; got != "http://other-city-api.team-a.svc:8372" {
		t.Errorf("other city: GC_K8S_API_URL = %q", got)
	}
	if hosts := SupervisorAPIHosts(other); hosts[2] != "other-city-api.team-a.svc" {
		t.Errorf("other city: allowed host = %q", hosts[2])
	}

	// Absent, explicit false, or no spec.supervisor.api: the variable is not set.
	for _, tc := range []struct {
		name string
		c    *gascityv1alpha1.City
	}{
		{"field absent", apiCity()},
		{"field false", admitCity(t, apiCity(), false)},
		{"api absent", gitCity("example", "example-city")},
	} {
		if _, ok := envMap(stsOf(tc.c).Spec.Template.Spec.Containers[0].Env)["GC_K8S_API_URL"]; ok {
			t.Errorf("%s: GC_K8S_API_URL is set", tc.name)
		}
	}
}

func TestSupervisorAPISessionPodsIngress(t *testing.T) {
	has8372 := func(r networkingv1.NetworkPolicyIngressRule) bool {
		for _, p := range r.Ports {
			if p.Port.IntValue() == gascityv1alpha1.SupervisorAPIPort {
				return true
			}
		}
		return false
	}
	apiRuleIndices := func(rules []networkingv1.NetworkPolicyIngressRule) []int {
		var out []int
		for i, r := range rules {
			if has8372(r) {
				out = append(out, i)
			}
		}
		return out
	}

	// True, no peers: one rule on TCP 8372, from Pods labelled app=gc-agent in
	// the namespace, and nothing admits any other Pod to 8372 or any port.
	c := admitCity(t, apiCity(func(a *gascityv1alpha1.SupervisorAPISpec) { a.Peers = nil }), true)
	rules := supervisorIngressRules(c, "gascity-system")
	for i, r := range rules {
		if len(r.Ports) == 0 {
			t.Errorf("rule %d has no ports, so it admits every port: %+v", i, r)
		}
	}
	idx := apiRuleIndices(rules)
	if len(rules) != 3 || !reflect.DeepEqual(idx, []int{2}) {
		t.Fatalf("rules = %+v, want the 8372 rule only as the last of three", rules)
	}
	api := rules[2]
	if len(api.From) != 1 || api.From[0].NamespaceSelector != nil ||
		!reflect.DeepEqual(api.From[0].PodSelector, &metav1.LabelSelector{MatchLabels: map[string]string{"app": "gc-agent"}}) ||
		len(api.Ports) != 1 || api.Ports[0].Protocol == nil || *api.Ports[0].Protocol != corev1.ProtocolTCP {
		t.Errorf("session Pods rule = %+v: PodSelector app=gc-agent, no NamespaceSelector, TCP 8372 only", api)
	}
	if got := rulePortValues(rules[0]); !reflect.DeepEqual(got, []int{8080}) {
		t.Errorf("namespace rule ports = %v, want 8080 only", got)
	}

	// True with a peer: the peer's rule stands and the session Pods' rule is
	// added beside it; the namespace still reaches 8080 only.
	c = sessionPodsCity(t)
	rules = supervisorIngressRules(c, "gascity-system")
	idx = apiRuleIndices(rules)
	if len(rules) != 4 || !reflect.DeepEqual(idx, []int{2, 3}) {
		t.Fatalf("rules with a peer = %+v, want the peer rule and the session Pods rule on 8372", rules)
	}
	if !reflect.DeepEqual(rules[2].From, []networkingv1.NetworkPolicyPeer{{PodSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "dashboard"}}}}) ||
		!reflect.DeepEqual(rules[3].From, []networkingv1.NetworkPolicyPeer{{PodSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "gc-agent"}}}}) {
		t.Errorf("the 8372 rules admit %+v and %+v", rules[2].From, rules[3].From)
	}
	if got := rulePortValues(rules[0]); !reflect.DeepEqual(got, []int{8080}) {
		t.Errorf("namespace rule ports = %v, want 8080 only", got)
	}

	// Absent or false, with an API and without one: the rules are exactly
	// origin/main's.
	for _, tc := range []struct {
		name string
		c    *gascityv1alpha1.City
		want []networkingv1.NetworkPolicyIngressRule
	}{
		{"absent with api", apiCity(), expectedSessionPodsIngress(true, "dashboard")},
		{"false with api", admitCity(t, apiCity(), false), expectedSessionPodsIngress(true, "dashboard")},
		{"no api", gitCity("example", "example-city"), expectedSessionPodsIngress(false)},
	} {
		if got := supervisorIngressRules(tc.c, "gascity-system"); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: ingress rules = %+v, want %+v", tc.name, got, tc.want)
		}
	}

	// The sessions' policy is identical with the field true and false; with
	// networkPolicy: false no policy is written while the address is still given.
	trueCity, falseCity := sessionPodsCity(t), apiCity()
	npsTrue := CityNetworkPolicies(trueCity, "gascity-system", "")
	npsFalse := CityNetworkPolicies(falseCity, "gascity-system", "")
	if len(npsTrue) != 2 || len(npsFalse) != 2 || !reflect.DeepEqual(npsTrue[1], npsFalse[1]) {
		t.Errorf("the sessions policy changed with admitSessionPods: %+v vs %+v", npsTrue, npsFalse)
	}
	off := sessionPodsCity(t)
	off.Spec.Network.NetworkPolicy = ptr.To(false)
	if got := CityNetworkPolicies(off, "gascity-system", ""); got != nil {
		t.Errorf("networkPolicy: false still gives %+v", got)
	}
	if _, ok := envMap(stsOf(off).Spec.Template.Spec.Containers[0].Env)["GC_K8S_API_URL"]; !ok {
		t.Error("networkPolicy: false: the operator must still give GC_K8S_API_URL")
	}
}

func rulePortValues(r networkingv1.NetworkPolicyIngressRule) []int {
	var out []int
	for _, p := range r.Ports {
		out = append(out, p.Port.IntValue())
	}
	return out
}

// expectedSessionPodsIngress is the supervisor's ingress as origin/main builds
// it, for the tests that check the field changes nothing when absent or false.
func expectedSessionPodsIngress(withAPI bool, peers ...string) []networkingv1.NetworkPolicyIngressRule {
	tcp := corev1.ProtocolTCP
	agentPort := intstr.FromInt32(AgentPort)
	same := networkingv1.NetworkPolicyIngressRule{From: []networkingv1.NetworkPolicyPeer{{PodSelector: &metav1.LabelSelector{}}}}
	if withAPI {
		same.Ports = []networkingv1.NetworkPolicyPort{{Protocol: &tcp, Port: &agentPort}}
	}
	rules := []networkingv1.NetworkPolicyIngressRule{
		same,
		{
			From: []networkingv1.NetworkPolicyPeer{{
				NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"kubernetes.io/metadata.name": "gascity-system"}},
			}},
			Ports: []networkingv1.NetworkPolicyPort{{Protocol: &tcp, Port: &agentPort}},
		},
	}
	if len(peers) > 0 {
		apiPort := intstr.FromInt32(gascityv1alpha1.SupervisorAPIPort)
		var from []networkingv1.NetworkPolicyPeer
		for _, p := range peers {
			from = append(from, networkingv1.NetworkPolicyPeer{PodSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": p}}})
		}
		rules = append(rules, networkingv1.NetworkPolicyIngressRule{
			From:  from,
			Ports: []networkingv1.NetworkPolicyPort{{Protocol: &tcp, Port: &apiPort}},
		})
	}
	return rules
}

func TestSupervisorAPISessionPodsValidation(t *testing.T) {
	// No new refusal: every combination is accepted.
	accepted := []struct {
		name   string
		mutate func(c *gascityv1alpha1.City)
	}{
		{"with networkPolicy false", func(c *gascityv1alpha1.City) {
			c.Spec.Network.NetworkPolicy = ptr.To(false)
		}},
		{"with allowMutations and allowUnverified", func(c *gascityv1alpha1.City) {
			c.Spec.Supervisor.API.AllowMutations, c.Spec.Supervisor.API.AllowUnverified = true, true
		}},
		{"with verifyKeySecretRef", func(c *gascityv1alpha1.City) {
			c.Spec.Supervisor.API.AllowMutations, c.Spec.Supervisor.API.VerifyKeySecretRef = true, keyRef("k", "pub")
		}},
		{"with local sessions", func(c *gascityv1alpha1.City) {
			c.Spec.Sessions.Provider = gascityv1alpha1.SessionProviderHybrid
			c.Spec.Sessions.RemoteMatch = ""
		}},
	}
	for _, tc := range accepted {
		c := admitCity(t, apiCity(), true)
		tc.mutate(c)
		if err := validateSupervisorAPI(c); err != nil {
			t.Errorf("%s: refused: %v", tc.name, err)
		}
		if err := ValidateCitySpec(c); err != nil {
			t.Errorf("%s: ValidateCitySpec refused: %v", tc.name, err)
		}
	}

	// supervisor.toml does not change: no new key, the signed grant is still
	// write_auth_required.
	c := apiCity(func(a *gascityv1alpha1.SupervisorAPISpec) {
		a.AllowMutations, a.VerifyKeySecretRef = true, keyRef("k", "pub")
	})
	before := SupervisorConfigTOML(c)
	admitCity(t, c, true)
	got := SupervisorConfigTOML(c)
	if got != before || !strings.Contains(got, "write_auth_required = true") || strings.Contains(got, "admitSessionPods") || strings.Contains(got, "api_url") {
		t.Errorf("supervisor.toml changed with admitSessionPods:\n%s", got)
	}

	// GC_K8S_API_URL in spec.supervisor.env stays reserved.
	env := []corev1.EnvVar{{Name: "GC_K8S_API_URL", Value: "http://example-city-api.example.svc:8372"}}
	if got := ReservedEnvNames(env); !reflect.DeepEqual(got, []string{"GC_K8S_API_URL"}) {
		t.Errorf("ReservedEnvNames = %v, want [GC_K8S_API_URL]", got)
	}
}

func TestSupervisorAPISessionPodsReconcile(t *testing.T) {
	ns := newNamespace(t)
	withDolt(t, ns)
	e := newCityEnv()
	ctx := context.Background()

	c := gitCity(ns, "example-city")
	c.Spec.Supervisor.API = &gascityv1alpha1.SupervisorAPISpec{Peers: []gascityv1alpha1.SupervisorAPIPeer{apiPeer("dashboard")}}
	createCity(t, c)
	e.reconcile(t, ns, "example-city")

	sts := getSTS(t, ns, "example-city")
	baseHash := sts.Annotations[AnnotationSpecHash]
	getNP := func() *networkingv1.NetworkPolicy {
		t.Helper()
		np := &networkingv1.NetworkPolicy{}
		if err := k8s.Get(ctx, key(ns, "example-city-supervisor"), np); err != nil {
			t.Fatal(err)
		}
		return np
	}
	baseIngress := getNP().Spec.Ingress

	setAdmit := func(admit bool) {
		t.Helper()
		got := getCity(t, ns, "example-city")
		admitCity(t, got, admit)
		if err := k8s.Update(ctx, got); err != nil {
			t.Fatal(err)
		}
		e.reconcile(t, ns, "example-city")
	}
	hasAgentRule := func(rules []networkingv1.NetworkPolicyIngressRule) bool {
		for _, r := range rules {
			for _, f := range r.From {
				if f.PodSelector != nil && f.NamespaceSelector == nil &&
					reflect.DeepEqual(f.PodSelector.MatchLabels, map[string]string{"app": "gc-agent"}) {
					for _, p := range r.Ports {
						if p.Port.IntValue() == 8372 {
							return true
						}
					}
				}
			}
		}
		return false
	}

	// Turning the field on changes the env, so the template hash moves (the
	// supervisor Pod is replaced) and the policy gains the session Pods' rule.
	setAdmit(true)
	stsOn := getSTS(t, ns, "example-city")
	if stsOn.Annotations[AnnotationSpecHash] == baseHash {
		t.Error("admitSessionPods: true left the template hash as it was: the supervisor Pod keeps its old env")
	}
	env := envMap(containerOf(stsOn).Env)
	if got := env["GC_K8S_API_URL"].Value; got != "http://example-city-api."+ns+".svc:8372" {
		t.Errorf("after admitSessionPods: true, GC_K8S_API_URL = %q", got)
	}
	if !hasAgentRule(getNP().Spec.Ingress) {
		t.Errorf("policy after admitSessionPods: true lacks the app=gc-agent rule on 8372: %+v", getNP().Spec.Ingress)
	}

	// Turning it off again puts the hash and the policy back.
	setAdmit(false)
	stsOff := getSTS(t, ns, "example-city")
	if stsOff.Annotations[AnnotationSpecHash] != baseHash {
		t.Error("admitSessionPods: false did not restore the template hash")
	}
	if got := getNP().Spec.Ingress; !reflect.DeepEqual(got, baseIngress) {
		t.Errorf("admitSessionPods: false left the policy changed: %+v", got)
	}

	// A change of peers alone still writes neither the template nor the Pod.
	rvBefore := stsOff.ResourceVersion
	got := getCity(t, ns, "example-city")
	got.Spec.Supervisor.API.Peers = append(got.Spec.Supervisor.API.Peers, apiPeer("viewer"))
	if err := k8s.Update(ctx, got); err != nil {
		t.Fatal(err)
	}
	e.reconcile(t, ns, "example-city")
	stsAfter := getSTS(t, ns, "example-city")
	if stsAfter.ResourceVersion != rvBefore || stsAfter.Annotations[AnnotationSpecHash] != baseHash {
		t.Error("a change of peers wrote the StatefulSet (and so replaced the Pod)")
	}
	ingress := getNP().Spec.Ingress
	if len(ingress) != 3 || len(ingress[2].From) != 2 || hasAgentRule(ingress) {
		t.Errorf("the policy did not follow the peers alone: %+v", ingress)
	}

	// A repeated pass writes nothing.
	stsRV := getSTS(t, ns, "example-city").ResourceVersion
	cm, err := getCM(ns, "example-city-supervisor")
	if err != nil {
		t.Fatal(err)
	}
	svc := &corev1.Service{}
	if err := k8s.Get(ctx, key(ns, "example-city-api"), svc); err != nil {
		t.Fatal(err)
	}
	supervisorNP := getNP()
	sessionsNP := &networkingv1.NetworkPolicy{}
	if err := k8s.Get(ctx, key(ns, "example-city-sessions"), sessionsNP); err != nil {
		t.Fatal(err)
	}
	e.reconcile(t, ns, "example-city")
	if got := getSTS(t, ns, "example-city").ResourceVersion; got != stsRV {
		t.Error("a repeated pass wrote the StatefulSet")
	}
	if got, _ := getCM(ns, "example-city-supervisor"); got.ResourceVersion != cm.ResourceVersion {
		t.Error("a repeated pass wrote the ConfigMap")
	}
	svc2 := &corev1.Service{}
	if err := k8s.Get(ctx, key(ns, "example-city-api"), svc2); err != nil {
		t.Fatal(err)
	}
	if svc2.ResourceVersion != svc.ResourceVersion {
		t.Error("a repeated pass wrote the Service")
	}
	if got := getNP(); got.ResourceVersion != supervisorNP.ResourceVersion {
		t.Error("a repeated pass wrote the supervisor NetworkPolicy")
	}
	sessionsNP2 := &networkingv1.NetworkPolicy{}
	if err := k8s.Get(ctx, key(ns, "example-city-sessions"), sessionsNP2); err != nil {
		t.Fatal(err)
	}
	if sessionsNP2.ResourceVersion != sessionsNP.ResourceVersion {
		t.Error("a repeated pass wrote the sessions NetworkPolicy")
	}
}

func TestCRDSupervisorAPISessionPods(t *testing.T) {
	ns := newNamespace(t)
	ctx := context.Background()
	gvk := gascityv1alpha1.GroupVersion.WithKind("City")

	// Read through unstructured maps, so this compiles on a tree whose Go type
	// has no admitSessionPods field yet.
	getRaw := func(name string) map[string]any {
		t.Helper()
		u := &unstructured.Unstructured{}
		u.SetGroupVersionKind(gvk)
		if err := k8s.Get(ctx, key(ns, name), u); err != nil {
			t.Fatalf("get City %s: %v", name, err)
		}
		return u.Object
	}
	apiOf := func(obj map[string]any) (map[string]any, bool) {
		spec, _ := obj["spec"].(map[string]any)
		sup, _ := spec["supervisor"].(map[string]any)
		api, ok := sup["api"].(map[string]any)
		return api, ok
	}

	// Create with the key present in the JSON sent to the API server: the old
	// tree's Go type would drop it before it got there.
	base := gitCity(ns, "admits")
	base.Spec.Supervisor.API = &gascityv1alpha1.SupervisorAPISpec{Peers: []gascityv1alpha1.SupervisorAPIPeer{apiPeer("dashboard")}}
	raw, err := json.Marshal(base)
	if err != nil {
		t.Fatal(err)
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatal(err)
	}
	obj["apiVersion"] = gvk.GroupVersion().String()
	obj["kind"] = gvk.Kind
	spec, _ := obj["spec"].(map[string]any)
	sup, _ := spec["supervisor"].(map[string]any)
	api, _ := sup["api"].(map[string]any)
	api["admitSessionPods"] = true
	u := &unstructured.Unstructured{Object: obj}
	u.SetGroupVersionKind(gvk)
	if err := k8s.Create(ctx, u); err != nil {
		t.Fatalf("create City with admitSessionPods: %v", err)
	}
	stored, _ := apiOf(getRaw("admits"))
	if stored == nil || stored["admitSessionPods"] != true {
		t.Errorf("stored spec.supervisor.api = %v, want admitSessionPods true", stored)
	}

	// Omitted: not stored true.
	omitted := gitCity(ns, "omits")
	omitted.Spec.Supervisor.API = &gascityv1alpha1.SupervisorAPISpec{Peers: []gascityv1alpha1.SupervisorAPIPeer{apiPeer("dashboard")}}
	createCity(t, omitted)
	stored, ok := apiOf(getRaw("omits"))
	if !ok {
		t.Fatal("spec.supervisor.api was not stored")
	}
	if v, _ := stored["admitSessionPods"].(bool); v {
		t.Error("omitted admitSessionPods was stored true")
	}

	// Without spec.supervisor.api, the API stays absent.
	createCity(t, gitCity(ns, "no-api"))
	if _, ok := apiOf(getRaw("no-api")); ok {
		t.Error("the CRD created spec.supervisor.api without one being set")
	}
}

// --- byte-for-byte baseline against origin/main ----------------------------------

type baselineObjects struct {
	Template        json.RawMessage `json:"template"`
	ConfigMap       json.RawMessage `json:"configMap"`
	Service         json.RawMessage `json:"service"`
	NetworkPolicies json.RawMessage `json:"networkPolicies"`
}

type baselineDoc struct {
	CityA baselineObjects `json:"cityA"`
	CityB baselineObjects `json:"cityB"`
}

const (
	baselineFixturePath = "testdata/admit-session-pods-baseline.json"
	baselineUpdateEnv   = "UPDATE_ADMIT_SESSION_PODS_BASELINE"
)

// baselineCities are the two Cities of the fixture: A without
// spec.supervisor.api, and B with an API (peers, allowMutations +
// allowUnverified) and supervisor settings that reach the template (env,
// resources, cityMountPath).
func baselineCities() (a, b *gascityv1alpha1.City) {
	a = gitCity("example", "example-city")
	b = gitCity("example", "example-city")
	b.Spec.Supervisor.CityMountPath = "/workspace"
	b.Spec.Supervisor.Env = []corev1.EnvVar{{Name: "EXAMPLE_VAR", Value: "example"}}
	b.Spec.Supervisor.Resources = corev1.ResourceRequirements{
		Limits: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("1")},
	}
	b.Spec.Supervisor.API = &gascityv1alpha1.SupervisorAPISpec{
		Peers:           []gascityv1alpha1.SupervisorAPIPeer{apiPeer("dashboard")},
		AllowMutations:  true,
		AllowUnverified: true,
	}
	return a, b
}

func baselineOf(t *testing.T, c *gascityv1alpha1.City) baselineObjects {
	t.Helper()
	must := func(v any) json.RawMessage {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	out := baselineObjects{
		Template:        must(CityStatefulSet(c, DoltTarget{Host: "d.example.svc", Port: 3307}, "img").Spec.Template),
		NetworkPolicies: must(CityNetworkPolicies(c, "gascity-system", "")),
		ConfigMap:       json.RawMessage("null"),
		Service:         json.RawMessage("null"),
	}
	if apiSpec(c) != nil {
		out.ConfigMap = must(SupervisorConfigMap(c))
		out.Service = must(CityAPIService(c))
	}
	return out
}

// The fixture internal/controller/testdata/admit-session-pods-baseline.json was
// captured on a clean origin/main worktree at 3639005, before any controller
// change, with:
//
//	UPDATE_ADMIT_SESSION_PODS_BASELINE=1 go test ./internal/controller -run 'SupervisorAPISessionPodsBaseline$' -count=1
//
// Without the variable the test compares against it.
func TestSupervisorAPISessionPodsBaseline(t *testing.T) {
	a, b := baselineCities()
	got := baselineDoc{CityA: baselineOf(t, a), CityB: baselineOf(t, b)}
	if os.Getenv(baselineUpdateEnv) != "" {
		raw, err := json.Marshal(got)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(baselineFixturePath, append(raw, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Logf("wrote %s", baselineFixturePath)
		return
	}
	raw, err := os.ReadFile(baselineFixturePath)
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	var want baselineDoc
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatalf("fixture is not the baseline document: %v", err)
	}
	compare := func(name string, got, want baselineObjects) {
		t.Helper()
		if !bytes.Equal(got.Template, want.Template) {
			t.Errorf("%s: the pod template differs from the origin/main fixture", name)
		}
		if !bytes.Equal(got.ConfigMap, want.ConfigMap) {
			t.Errorf("%s: the supervisor ConfigMap differs from the origin/main fixture", name)
		}
		if !bytes.Equal(got.Service, want.Service) {
			t.Errorf("%s: the API Service differs from the origin/main fixture", name)
		}
		if !bytes.Equal(got.NetworkPolicies, want.NetworkPolicies) {
			t.Errorf("%s: the NetworkPolicies differ from the origin/main fixture", name)
		}
	}
	compare("city A (no API)", got.CityA, want.CityA)
	compare("city B (API, admitSessionPods absent)", got.CityB, want.CityB)

	// Explicit false is the same bytes as absent.
	_, bFalse := baselineCities()
	admitCity(t, bFalse, false)
	compare("city B (admitSessionPods false)", baselineOf(t, bFalse), want.CityB)

	// True changes the template and the policy, sets the variable and adds the rule.
	_, bTrue := baselineCities()
	admitCity(t, bTrue, true)
	gotTrue := baselineOf(t, bTrue)
	if bytes.Equal(gotTrue.Template, want.CityB.Template) {
		t.Error("admitSessionPods: true left the pod template as origin/main produced it")
	}
	if bytes.Equal(gotTrue.NetworkPolicies, want.CityB.NetworkPolicies) {
		t.Error("admitSessionPods: true left the NetworkPolicies as origin/main produced them")
	}
	if _, ok := envMap(containerOf(stsOf(bTrue)).Env)["GC_K8S_API_URL"]; !ok {
		t.Error("admitSessionPods: true did not set GC_K8S_API_URL")
	}
	foundRule := false
	for _, np := range CityNetworkPolicies(bTrue, "gascity-system", "") {
		if np.Name != SupervisorNetworkPolicyName("example-city") {
			continue
		}
		for _, r := range np.Spec.Ingress {
			for _, f := range r.From {
				if f.PodSelector != nil && f.NamespaceSelector == nil &&
					reflect.DeepEqual(f.PodSelector.MatchLabels, map[string]string{"app": "gc-agent"}) {
					for _, p := range r.Ports {
						if p.Port.IntValue() == 8372 {
							foundRule = true
						}
					}
				}
			}
		}
	}
	if !foundRule {
		t.Error("admitSessionPods: true did not add the app=gc-agent rule on 8372")
	}
}
