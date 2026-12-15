package controller

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/yaml"
)

// gcGrant is one (API group, resource, verb) triple gc uses, with its call site.
type gcGrant struct {
	group, resource, verb string
	usedAt                string // call site in gc's internal/runtime/k8s
}

// gcSupervisorGrants lists the (group, resource, verb) triples the Kubernetes
// session provider of gc uses, read from internal/runtime/k8s at
// edge-170-g9dbc949cc (commit 9dbc949cc036eaffb559bf0e55383e70e0d233b8).
// Re-read this table when the gc version of the runtime image moves.
//
// Leases and ConfigMaps are deliberately absent: the provider calls neither.
var gcSupervisorGrants = []gcGrant{
	{"", "pods", "create", "exec.go:42 createPod"},
	{"", "pods", "get", "exec.go:46 getPod"},
	{"", "pods", "list", "exec.go:60 listPods; informer.go:374 (informer LIST)"},
	{"", "pods", "watch", "informer.go:377 (informer WATCH)"},
	{"", "pods", "delete", "exec.go:50 deletePod"},
	{"", "pods/exec", "create", "exec.go:68-83 execInPod (SPDY POST)"},
	// Derived from kubectl's behavior rather than a call in gc's own code:
	// kubectl exec opens a WebSocket upgrade, which the API server authorizes
	// as get on pods/exec.
	{"", "pods/exec", "get", "provider.go:904-918 Attach: kubectl exec -it (WebSocket upgrade is authorized as get)"},
}

type grantKey struct {
	group, resource, verb string
}

// checkGrants compares a set of RBAC rules with the expected pairs the way the
// API server matches them. It returns the missing pairs in the order of want
// and the literal surplus triples sorted and de-duplicated.
func checkGrants(rules []rbacv1.PolicyRule, want []gcGrant) (missing []gcGrant, surplus []string) {
	inTable := make(map[grantKey]bool, len(want))
	for _, g := range want {
		inTable[grantKey{g.group, g.resource, g.verb}] = true
	}

	for _, g := range want {
		granted := false
		for _, rule := range rules {
			if ruleGrants(rule, g) {
				granted = true
				break
			}
		}
		if !granted {
			missing = append(missing, g)
		}
	}

	seen := map[string]bool{}
	addSurplus := func(line string) {
		if !seen[line] {
			seen[line] = true
			surplus = append(surplus, line)
		}
	}
	for _, rule := range rules {
		for _, url := range rule.NonResourceURLs {
			for _, verb := range rule.Verbs {
				addSurplus(url + " " + verb + " (nonResourceURL)")
			}
		}
		suffix := ""
		if len(rule.ResourceNames) > 0 {
			suffix = " (resourceNames: " + strings.Join(rule.ResourceNames, ", ") + ")"
		}
		for _, group := range rule.APIGroups {
			for _, resource := range rule.Resources {
				name := resource
				if group != "" {
					name = group + "/" + resource
				}
				for _, verb := range rule.Verbs {
					if len(rule.ResourceNames) == 0 && inTable[grantKey{group, resource, verb}] {
						continue
					}
					addSurplus(name + " " + verb + suffix)
				}
			}
		}
	}
	sort.Strings(surplus)
	return missing, surplus
}

func ruleGrants(rule rbacv1.PolicyRule, g gcGrant) bool {
	if len(rule.ResourceNames) > 0 || len(rule.NonResourceURLs) > 0 {
		return false
	}
	return matchesAny(rule.APIGroups, g.group) &&
		resourceMatchesAny(rule.Resources, g.resource) &&
		matchesAny(rule.Verbs, g.verb)
}

func matchesAny(values []string, want string) bool {
	for _, v := range values {
		if v == "*" || v == want {
			return true
		}
	}
	return false
}

// resourceMatchesAny mirrors RBAC's ResourceMatches: exact, "*", and for a
// subresource a/b the form "*/b" (RBAC has no "a/*" form).
func resourceMatchesAny(resources []string, want string) bool {
	if matchesAny(resources, want) {
		return true
	}
	if _, b, ok := strings.Cut(want, "/"); ok {
		return matchesAny(resources, "*/"+b)
	}
	return false
}

func supervisorRoleFromFile(t *testing.T, path string) *rbacv1.ClusterRole {
	t.Helper()
	b, err := os.ReadFile(repo(filepath.FromSlash(path)))
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var role rbacv1.ClusterRole
	if err := yaml.Unmarshal(b, &role); err != nil {
		t.Fatalf("decode %s as ClusterRole: %v", path, err)
	}
	if role.Kind != "ClusterRole" {
		t.Fatalf("%s: kind %q, want ClusterRole", path, role.Kind)
	}
	if role.Name != SupervisorClusterRole {
		t.Fatalf("%s: name %q, want %q", path, role.Name, SupervisorClusterRole)
	}
	return &role
}

func supervisorRoleFromInstall(t *testing.T) *rbacv1.ClusterRole {
	t.Helper()
	b, err := os.ReadFile(repo("dist", "install.yaml"))
	if err != nil {
		t.Fatalf("read dist/install.yaml: %v", err)
	}
	var found []*rbacv1.ClusterRole
	for _, doc := range decodeDocs(t, b) {
		if doc.GetKind() != "ClusterRole" || doc.GetName() != SupervisorClusterRole {
			continue
		}
		var role rbacv1.ClusterRole
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(doc.Object, &role); err != nil {
			t.Fatalf("decode ClusterRole %s from dist/install.yaml: %v", SupervisorClusterRole, err)
		}
		found = append(found, &role)
	}
	if len(found) != 1 {
		t.Fatalf("dist/install.yaml: found %d ClusterRole %q, want exactly 1", len(found), SupervisorClusterRole)
	}
	return found[0]
}

func TestSupervisorRoleCoversGcCalls(t *testing.T) {
	cases := []struct {
		name string
		load func(t *testing.T) *rbacv1.ClusterRole
	}{
		{
			name: "config/rbac/supervisor_clusterrole.yaml",
			load: func(t *testing.T) *rbacv1.ClusterRole {
				return supervisorRoleFromFile(t, "config/rbac/supervisor_clusterrole.yaml")
			},
		},
		{name: "dist/install.yaml", load: supervisorRoleFromInstall},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			role := tc.load(t)
			missing, surplus := checkGrants(role.Rules, gcSupervisorGrants)
			for _, g := range missing {
				t.Errorf("supervisor role (%s) lacks verb %q on %q: used by gc at %s", tc.name, g.verb, g.resource, g.usedAt)
			}
			for _, s := range surplus {
				t.Logf("supervisor role (%s) grants %q, which gc does not use (table: gc edge-170-g9dbc949cc)", tc.name, s)
			}
		})
	}
}

func TestCheckGrants(t *testing.T) {
	execRule := func(verbs ...string) rbacv1.PolicyRule {
		return rbacv1.PolicyRule{APIGroups: []string{""}, Resources: []string{"pods/exec"}, Verbs: verbs}
	}
	podsRule := func(verbs ...string) rbacv1.PolicyRule {
		return rbacv1.PolicyRule{APIGroups: []string{""}, Resources: []string{"pods"}, Verbs: verbs}
	}
	fullPods := []string{"get", "list", "watch", "create", "delete"}
	// baseRules mirrors the shipped role in memory, so a surplus in the file
	// does not make this matcher test fail.
	baseRules := []rbacv1.PolicyRule{
		podsRule(fullPods...),
		execRule("create", "get"),
	}

	cases := []struct {
		name        string
		rules       []rbacv1.PolicyRule
		wantMissing []string
		wantSurplus []string
	}{
		{
			name:  "a shipped rules",
			rules: baseRules,
		},
		{
			name: "b pods without watch",
			rules: []rbacv1.PolicyRule{
				podsRule("get", "list", "create", "delete"),
				execRule("create", "get"),
			},
			wantMissing: []string{"pods watch"},
		},
		{
			name: "c pods without delete",
			rules: []rbacv1.PolicyRule{
				podsRule("get", "list", "watch", "create"),
				execRule("create", "get"),
			},
			wantMissing: []string{"pods delete"},
		},
		{
			name: "d pods/exec without create",
			rules: []rbacv1.PolicyRule{
				podsRule(fullPods...),
				execRule("get"),
			},
			wantMissing: []string{"pods/exec create"},
		},
		{
			name: "e pods without watch and delete",
			rules: []rbacv1.PolicyRule{
				podsRule("get", "list", "create"),
				execRule("create", "get"),
			},
			wantMissing: []string{"pods watch", "pods delete"},
		},
		{
			name: "f wildcard verbs",
			rules: []rbacv1.PolicyRule{
				podsRule("*"),
				execRule("create", "get"),
			},
			wantSurplus: []string{"pods *"},
		},
		{
			name: "f1 star-slash subresource",
			rules: []rbacv1.PolicyRule{
				podsRule(fullPods...),
				{APIGroups: []string{""}, Resources: []string{"*/exec"}, Verbs: []string{"create", "get"}},
			},
			wantSurplus: []string{"*/exec create", "*/exec get"},
		},
		{
			name: "f2 resource-slash-star is not RBAC",
			rules: []rbacv1.PolicyRule{
				podsRule(fullPods...),
				{APIGroups: []string{""}, Resources: []string{"pods/*"}, Verbs: []string{"create", "get"}},
			},
			wantMissing: []string{"pods/exec create", "pods/exec get"},
			wantSurplus: []string{"pods/* create", "pods/* get"},
		},
		{
			name: "g resourceNames",
			rules: []rbacv1.PolicyRule{
				{APIGroups: []string{""}, Resources: []string{"pods"}, ResourceNames: []string{"x"}, Verbs: fullPods},
				execRule("create", "get"),
			},
			wantMissing: []string{"pods create", "pods get", "pods list", "pods watch", "pods delete"},
			wantSurplus: []string{
				"pods create (resourceNames: x)",
				"pods delete (resourceNames: x)",
				"pods get (resourceNames: x)",
				"pods list (resourceNames: x)",
				"pods watch (resourceNames: x)",
			},
		},
		{
			name: "h wrong api group",
			rules: []rbacv1.PolicyRule{
				{APIGroups: []string{"apps"}, Resources: []string{"pods"}, Verbs: fullPods},
				execRule("create", "get"),
			},
			wantMissing: []string{"pods create", "pods get", "pods list", "pods watch", "pods delete"},
			wantSurplus: []string{"apps/pods create", "apps/pods delete", "apps/pods get", "apps/pods list", "apps/pods watch"},
		},
		{
			name: "h2 wildcard group keeps the group in surplus",
			rules: append(append([]rbacv1.PolicyRule{}, baseRules...),
				rbacv1.PolicyRule{APIGroups: []string{"*"}, Resources: []string{"pods"}, Verbs: []string{"get"}}),
			wantSurplus: []string{"*/pods get"},
		},
		{
			name:        "i surplus patch on pods",
			rules:       append(append([]rbacv1.PolicyRule{}, baseRules...), podsRule("patch")),
			wantSurplus: []string{"pods patch"},
		},
		{
			name: "j nonResourceURLs logged, not granting",
			rules: append(append([]rbacv1.PolicyRule{}, baseRules...),
				rbacv1.PolicyRule{NonResourceURLs: []string{"/healthz"}, Verbs: []string{"get"}}),
			wantSurplus: []string{"/healthz get (nonResourceURL)"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			missing, surplus := checkGrants(tc.rules, gcSupervisorGrants)
			var gotMissing []string
			for _, g := range missing {
				gotMissing = append(gotMissing, g.resource+" "+g.verb)
			}
			if strings.Join(gotMissing, ", ") != strings.Join(tc.wantMissing, ", ") {
				t.Errorf("missing = %v, want %v", gotMissing, tc.wantMissing)
			}
			if strings.Join(surplus, ", ") != strings.Join(tc.wantSurplus, ", ") {
				t.Errorf("surplus = %v, want %v", surplus, tc.wantSurplus)
			}
		})
	}
}
