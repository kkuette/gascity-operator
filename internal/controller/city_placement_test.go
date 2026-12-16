package controller

import (
	"encoding/json"
	"reflect"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/utils/ptr"

	gascityv1alpha1 "github.com/gastownhall/gascity-operator/api/v1alpha1"
)

// --- where the sessions' Pods run -----------------------------------------------

func TestSessionPodsFollowTheSupervisorsPlacement(t *testing.T) {
	tol := []corev1.Toleration{{Key: "gc-taint", Operator: corev1.TolerationOpEqual, Value: "true", Effect: corev1.TaintEffectNoSchedule}}

	// Nothing asked anywhere: gc is told nothing.
	env := stsEnv(podsCity())
	for _, n := range []string{"GC_K8S_NODE_SELECTOR", "GC_K8S_TOLERATIONS"} {
		if _, ok := env[n]; ok {
			t.Errorf("%s is set while no placement is asked", n)
		}
	}

	// The supervisor's placement is the default of the sessions'.
	c := podsCity()
	c.Spec.Supervisor.NodeSelector = map[string]string{"gc-taint": "true"}
	c.Spec.Supervisor.Tolerations = tol
	env = stsEnv(c)
	if got := env["GC_K8S_NODE_SELECTOR"].Value; got != `{"gc-taint":"true"}` {
		t.Fatalf("GC_K8S_NODE_SELECTOR = %s", got)
	}
	var gotTol []corev1.Toleration
	if err := json.Unmarshal([]byte(env["GC_K8S_TOLERATIONS"].Value), &gotTol); err != nil || !reflect.DeepEqual(gotTol, tol) {
		t.Fatalf("GC_K8S_TOLERATIONS = %s (%v)", env["GC_K8S_TOLERATIONS"].Value, err)
	}

	// The sessions' own placement wins.
	c.Spec.Sessions.K8s.NodeSelector = map[string]string{"pool": "agents"}
	c.Spec.Sessions.K8s.Tolerations = []corev1.Toleration{{Key: "agents", Operator: corev1.TolerationOpExists}}
	env = stsEnv(c)
	if got := env["GC_K8S_NODE_SELECTOR"].Value; got != `{"pool":"agents"}` {
		t.Fatalf("GC_K8S_NODE_SELECTOR = %s", got)
	}
	if got := env["GC_K8S_TOLERATIONS"].Value; got != `[{"key":"agents","operator":"Exists"}]` {
		t.Fatalf("GC_K8S_TOLERATIONS = %s", got)
	}

	// A ReadWriteMany volume, or no city volume in the sessions: they need not
	// share the supervisor's node, so its selector is not theirs. Its
	// tolerations still are: a toleration allows, it does not place.
	for name, loosen := range map[string]func(*gascityv1alpha1.City){
		"ReadWriteMany": func(c *gascityv1alpha1.City) {
			c.Spec.Supervisor.Storage.AccessModes = []corev1.PersistentVolumeAccessMode{corev1.ReadWriteMany}
		},
		"no city volume": func(c *gascityv1alpha1.City) { c.Spec.Sessions.K8s.MountCityVolume = ptr.To(false) },
	} {
		free := podsCity()
		free.Spec.Supervisor.NodeSelector = map[string]string{"gc-taint": "true"}
		free.Spec.Supervisor.Tolerations = tol
		loosen(free)
		env = stsEnv(free)
		if v, ok := env["GC_K8S_NODE_SELECTOR"]; ok {
			t.Errorf("%s: GC_K8S_NODE_SELECTOR = %s, the supervisor's selector must not be passed", name, v.Value)
		}
		if _, ok := env["GC_K8S_TOLERATIONS"]; !ok {
			t.Errorf("%s: the supervisor's tolerations are not passed", name)
		}
		free.Spec.Sessions.K8s.NodeSelector = map[string]string{"pool": "agents"}
		if got := stsEnv(free)["GC_K8S_NODE_SELECTOR"].Value; got != `{"pool":"agents"}` {
			t.Errorf("%s: the sessions' own selector: GC_K8S_NODE_SELECTOR = %s", name, got)
		}
	}

	// No session in a Pod: nothing is said.
	c.Spec.Sessions.Provider = gascityv1alpha1.SessionProviderHybrid
	env = stsEnv(c)
	for _, n := range []string{"GC_K8S_NODE_SELECTOR", "GC_K8S_TOLERATIONS"} {
		if _, ok := env[n]; ok {
			t.Errorf("%s is set while no session runs in a Pod", n)
		}
	}
}
