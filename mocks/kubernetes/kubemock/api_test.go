package kubemock

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestObjectCreatedInScopeAIsNotVisibleInScopeB(t *testing.T) {
	t.Parallel()
	r := newRig(t, 0)
	a, b := r.open("scope-a-run"), r.open("scope-b-run")
	if got := a.call(http.MethodPost, cmPath, configMap("acme-example-cm", nil)); got.status != http.StatusCreated {
		t.Fatalf("create in A answered %d: %s", got.status, got.body)
	}
	if got := a.call(http.MethodGet, cmPath+"/acme-example-cm", nil); got.status != http.StatusOK {
		t.Fatalf("the object is not visible in the scope that created it: %d", got.status)
	}
	if got := b.call(http.MethodGet, cmPath+"/acme-example-cm", nil); got.status != http.StatusNotFound {
		t.Fatalf("scope B answered %d for an object created in scope A, want 404", got.status)
	}
	items := b.call(http.MethodGet, cmPath, nil).json(t)["items"].([]any)
	if len(items) != 0 {
		t.Fatalf("scope B lists %d configmaps, want 0", len(items))
	}
}

func TestCreateGetUpdateDeleteRoundTrip(t *testing.T) {
	t.Parallel()
	s := newRig(t, 0).open("crud-roundtrip")
	created := s.call(http.MethodPost, podPath, pod("acme-example-pod"))
	if created.status != http.StatusCreated {
		t.Fatalf("create answered %d: %s", created.status, created.body)
	}
	obj := created.json(t)
	for _, f := range []string{"uid", "resourceVersion", "creationTimestamp"} {
		if str(path(obj, "metadata", f)) == "" {
			t.Errorf("the server did not set metadata.%s", f)
		}
	}
	if str(path(obj, "metadata", "namespace")) != "default" || str(path(obj, "status", "phase")) != "Pending" {
		t.Errorf("namespace or phase not defaulted: %v", obj)
	}
	path(obj, "metadata").(map[string]any)["labels"] = map[string]any{"tier": "gold"}
	updated := s.call(http.MethodPut, podPath+"/acme-example-pod", obj)
	if updated.status != http.StatusOK || str(path(updated.json(t), "metadata", "labels", "tier")) != "gold" {
		t.Fatalf("update answered %d: %s", updated.status, updated.body)
	}
	del := s.call(http.MethodDelete, podPath+"/acme-example-pod", nil)
	if del.status != http.StatusOK || str(path(del.json(t), "kind")) != "Pod" {
		t.Fatalf("delete answered %d: %s", del.status, del.body)
	}
	if got := s.call(http.MethodGet, podPath+"/acme-example-pod", nil); got.status != http.StatusNotFound {
		t.Fatalf("a deleted pod answered %d, want 404", got.status)
	}
}

func TestListFiltersByLabelSelector(t *testing.T) {
	t.Parallel()
	s := newRig(t, 0).open("list-selector")
	for name, tier := range map[string]string{"acme-example-a": "gold", "acme-example-b": "silver", "acme-example-c": "gold"} {
		p := pod(name)
		path(p, "metadata").(map[string]any)["labels"] = map[string]any{"tier": tier}
		s.call(http.MethodPost, podPath, p)
	}
	cases := map[string]int{
		"tier=gold": 2, "tier==silver": 1, "tier!=gold": 1, "tier": 3, "!tier": 0,
		"tier in (gold,silver)": 3, "tier notin (gold)": 1, "tier=gold,tier!=gold": 0, "": 3,
	}
	for sel, want := range cases {
		r := s.call(http.MethodGet, podPath+"?labelSelector="+strings.ReplaceAll(sel, " ", "%20"), nil)
		if got := len(r.json(t)["items"].([]any)); r.status != http.StatusOK || got != want {
			t.Errorf("labelSelector %q returned %d items (status %d), want %d", sel, got, r.status, want)
		}
	}
}

// TestListRejectsMalformedLabelSelectors reproduces the backlog item O2: the
// mock must refuse selectors a real API server refuses, with 400 BadRequest,
// while a valid selector still filters.
func TestListRejectsMalformedLabelSelectors(t *testing.T) {
	t.Parallel()
	s := newRig(t, 0).open("list-malformed-selector")
	for _, name := range []string{"acme-example-one", "acme-example-two"} {
		p := pod(name)
		path(p, "metadata").(map[string]any)["labels"] = map[string]any{"tier": "gold"}
		if r := s.call(http.MethodPost, podPath, p); r.status != http.StatusCreated {
			t.Fatalf("create %s answered %d: %s", name, r.status, r.body)
		}
	}

	bad := []string{"a=b=c", `a in ()`, "a=b c"}
	for _, sel := range bad {
		t.Run(sel, func(t *testing.T) {
			r := s.call(http.MethodGet, podPath+"?labelSelector="+url.QueryEscape(sel), nil)
			if r.status != http.StatusBadRequest {
				t.Fatalf("labelSelector %q answered %d, want 400: %s", sel, r.status, r.body)
			}
			st := r.json(t)
			if st["kind"] != "Status" || st["status"] != "Failure" {
				t.Fatalf("labelSelector %q answered %v, want a Status object", sel, st)
			}
			if got := str(st["reason"]); got != "BadRequest" {
				t.Errorf("labelSelector %q answered reason %q, want BadRequest", sel, got)
			}
			if got := int(st["code"].(float64)); got != http.StatusBadRequest {
				t.Errorf("labelSelector %q answered code %d, want 400", sel, got)
			}
		})
	}

	r := s.call(http.MethodGet, podPath+"?labelSelector="+url.QueryEscape("tier=gold"), nil)
	if r.status != http.StatusOK {
		t.Fatalf("a valid labelSelector answered %d: %s", r.status, r.body)
	}
	if got := len(r.json(t)["items"].([]any)); got != 2 {
		t.Errorf("a valid labelSelector returned %d items, want 2", got)
	}
}

// TestListFieldSelectorKeepsItsOwnValueRules covers the named review's B1: a field-selector
// value keeps its own value rules, so metadata.name= accepts a pod name of up to 253
// characters (a 71-character name here), while the label-selector path still refuses a
// value longer than 63 characters.
func TestListFieldSelectorKeepsItsOwnValueRules(t *testing.T) {
	t.Parallel()
	longName := strings.Repeat("a", 63) + "." + strings.Repeat("a", 7) // 71 characters
	if len(longName) != 71 {
		t.Fatalf("fixture is %d characters, want 71", len(longName))
	}
	s := newRig(t, 0).open("field-value-rules")
	if r := s.call(http.MethodPost, podPath, pod(longName)); r.status != http.StatusCreated {
		t.Fatalf("create %q answered %d: %s", longName, r.status, r.body)
	}

	cases := []struct {
		param, sel string
		wantOK     bool
		wantItems  int
	}{
		{param: "fieldSelector", sel: "metadata.name=" + longName, wantOK: true, wantItems: 1},
		{param: "fieldSelector", sel: "metadata.name=" + strings.Repeat("z", 71), wantOK: true, wantItems: 0},
		{param: "labelSelector", sel: "tier=" + longName, wantOK: false, wantItems: 0},
	}
	for _, tc := range cases {
		t.Run(tc.sel, func(t *testing.T) {
			r := s.call(http.MethodGet, podPath+"?"+tc.param+"="+url.QueryEscape(tc.sel), nil)
			if tc.wantOK {
				if r.status != http.StatusOK {
					t.Fatalf("%s=%q answered %d, want 200: %s", tc.param, tc.sel, r.status, r.body)
				}
				if got := len(r.json(t)["items"].([]any)); got != tc.wantItems {
					t.Errorf("%s=%q returned %d items, want %d", tc.param, tc.sel, got, tc.wantItems)
				}
			} else {
				if r.status != http.StatusBadRequest {
					t.Fatalf("%s=%q answered %d, want 400: %s", tc.param, tc.sel, r.status, r.body)
				}
				st := r.json(t)
				if st["kind"] != "Status" || st["status"] != "Failure" {
					t.Fatalf("%s=%q answered %v, want a Status object", tc.param, tc.sel, st)
				}
				if got := str(st["reason"]); got != "BadRequest" {
					t.Errorf("%s=%q answered reason %q, want BadRequest", tc.param, tc.sel, got)
				}
			}
		})
	}
}

// TestListInAndNotInKeepEmptySetMembers covers the named review's B2: empty members of an
// in/notin set are kept as "" and match k=""; only a list that is empty between the
// parentheses ("k in ()", "k in ( )") is refused.
func TestListInAndNotInKeepEmptySetMembers(t *testing.T) {
	t.Parallel()
	s := newRig(t, 0).open("set-empty-members")
	mk := func(labels map[string]string, names ...string) {
		for _, name := range names {
			p := pod(name)
			if labels != nil {
				l := map[string]any{}
				for k, v := range labels {
					l[k] = v
				}
				path(p, "metadata").(map[string]any)["labels"] = l
			}
			if r := s.call(http.MethodPost, podPath, p); r.status != http.StatusCreated {
				t.Fatalf("create %s answered %d: %s", name, r.status, r.body)
			}
		}
	}
	mk(map[string]string{"k": "x"}, "acme-example-with-x")
	mk(map[string]string{"k": ""}, "acme-example-empty")
	mk(nil, "acme-example-plain")

	cases := []struct {
		sel       string
		wantOK    bool
		wantItems int
	}{
		{sel: "k in (,)", wantOK: true, wantItems: 1},
		{sel: "k in (x,)", wantOK: true, wantItems: 2},
		{sel: "k notin (,)", wantOK: true, wantItems: 2},
		{sel: "k notin (x,)", wantOK: true, wantItems: 1},
		{sel: "k in (x)", wantOK: true, wantItems: 1},
		{sel: "k=x", wantOK: true, wantItems: 1},
		{sel: "k in ()", wantOK: false, wantItems: 0},
		{sel: "k in ( )", wantOK: false, wantItems: 0},
	}
	for _, tc := range cases {
		t.Run(tc.sel, func(t *testing.T) {
			r := s.call(http.MethodGet, podPath+"?labelSelector="+url.QueryEscape(tc.sel), nil)
			if tc.wantOK {
				if r.status != http.StatusOK {
					t.Fatalf("labelSelector %q answered %d, want 200: %s", tc.sel, r.status, r.body)
				}
				if got := len(r.json(t)["items"].([]any)); got != tc.wantItems {
					t.Errorf("labelSelector %q returned %d items, want %d", tc.sel, got, tc.wantItems)
				}
			} else {
				if r.status != http.StatusBadRequest {
					t.Fatalf("labelSelector %q answered %d, want 400: %s", tc.sel, r.status, r.body)
				}
				st := r.json(t)
				if st["kind"] != "Status" || st["status"] != "Failure" {
					t.Fatalf("labelSelector %q answered %v, want a Status object", tc.sel, st)
				}
				if got := str(st["reason"]); got != "BadRequest" {
					t.Errorf("labelSelector %q answered reason %q, want BadRequest", tc.sel, got)
				}
			}
		})
	}
}

func TestListAcrossNamespacesAndByFieldSelector(t *testing.T) {
	t.Parallel()
	s := newRig(t, 0).open("list-fields")
	s.call(http.MethodPost, listPath, map[string]any{"metadata": map[string]any{"name": "acme-example-ns"}})
	s.call(http.MethodPost, cmPath, configMap("acme-example-a", nil))
	s.call(http.MethodPost, "/api/v1/namespaces/acme-example-ns/configmaps", configMap("acme-example-b", nil))
	all := s.call(http.MethodGet, "/api/v1/configmaps", nil).json(t)["items"].([]any)
	if len(all) != 2 {
		t.Fatalf("a cluster-wide list returned %d configmaps, want 2", len(all))
	}
	one := s.call(http.MethodGet, "/api/v1/configmaps?fieldSelector=metadata.name%3Dacme-example-b", nil).json(t)["items"].([]any)
	if len(one) != 1 {
		t.Fatalf("a metadata.name field selector returned %d configmaps, want 1", len(one))
	}
}

func TestUpdateWithStaleResourceVersionConflictsAndUnchangedUpdateIsNoChange(t *testing.T) {
	t.Parallel()
	s := newRig(t, 0).open("update-rules")
	first := s.call(http.MethodPost, cmPath, configMap("acme-example-cm", map[string]string{"k": "v1"})).json(t)
	same := s.call(http.MethodPut, cmPath+"/acme-example-cm", first)
	if same.status != http.StatusOK || str(path(same.json(t), "metadata", "resourceVersion")) != str(path(first, "metadata", "resourceVersion")) {
		t.Fatalf("an update that changes nothing answered %d and moved the resourceVersion: %s", same.status, same.body)
	}
	changed := s.call(http.MethodPut, cmPath+"/acme-example-cm", map[string]any{
		"apiVersion": "v1", "kind": "ConfigMap", "data": map[string]any{"k": "v2"}, "metadata": first["metadata"],
	}).json(t)
	stale := map[string]any{"apiVersion": "v1", "kind": "ConfigMap", "data": map[string]any{"k": "v3"}, "metadata": first["metadata"]}
	r := s.call(http.MethodPut, cmPath+"/acme-example-cm", stale)
	if r.status != http.StatusConflict || r.json(t)["reason"] != "Conflict" {
		t.Fatalf("an update carrying the old resourceVersion answered %d %s, want 409 Conflict", r.status, r.body)
	}
	if str(path(changed, "metadata", "resourceVersion")) == str(path(first, "metadata", "resourceVersion")) {
		t.Fatal("a real change did not move the resourceVersion")
	}
}

func TestDeletingANamespaceDeletesWhatItHoldsAndTellsTheWatchers(t *testing.T) {
	t.Parallel()
	s := newRig(t, 0).open("namespace-cascade")
	s.call(http.MethodPost, listPath, map[string]any{"metadata": map[string]any{"name": "acme-example-ns"}})
	s.call(http.MethodPost, "/api/v1/namespaces/acme-example-ns/configmaps", configMap("acme-example-cm", nil))
	w := s.watch("/api/v1/configmaps?watch=true&resourceVersion=" + s.listRV("/api/v1/configmaps"))
	if r := s.call(http.MethodDelete, listPath+"/acme-example-ns", nil); r.status != http.StatusOK {
		t.Fatalf("namespace delete answered %d: %s", r.status, r.body)
	}
	if ev := w.mustNext(); ev.Type != "DELETED" || ev.name() != "acme-example-cm" {
		t.Fatalf("watch delivered %s %q, want DELETED acme-example-cm", ev.Type, ev.name())
	}
	if r := s.call(http.MethodGet, "/api/v1/namespaces/acme-example-ns/configmaps/acme-example-cm", nil); r.status != http.StatusNotFound {
		t.Fatalf("a configmap of a deleted namespace answered %d, want 404", r.status)
	}
}

func TestDeploymentReportsItsReplicasAndCountsGenerations(t *testing.T) {
	t.Parallel()
	s := newRig(t, 0).open("deployment-status")
	d := s.call(http.MethodPost, depPath, deployment("acme-example-web", 2)).json(t)
	if str(path(d, "kind")) != "Deployment" || path(d, "status", "readyReplicas") != float64(2) {
		t.Fatalf("deployment not stored with its status: %v", d)
	}
	path(d, "spec").(map[string]any)["replicas"] = 3
	u := s.call(http.MethodPut, depPath+"/acme-example-web", d).json(t)
	if path(u, "metadata", "generation") != float64(2) {
		t.Fatalf("a spec change did not bump metadata.generation: %v", path(u, "metadata"))
	}
}

func TestClientDiscoveryThenListCreateWatch(t *testing.T) {
	t.Parallel()
	s := newRig(t, 0).open("client-flow")
	for p, kind := range map[string]string{"/api": "APIVersions", "/apis": "APIGroupList", "/api/v1": "APIResourceList", "/apis/apps/v1": "APIResourceList", "/apis/apps": "APIGroup"} {
		if r := s.call(http.MethodGet, p, nil); r.status != http.StatusOK || r.json(t)["kind"] != kind {
			t.Errorf("GET %s answered %d %s, want 200 %s", p, r.status, r.body, kind)
		}
	}
	if r := s.call(http.MethodGet, "/version", nil); r.status != http.StatusOK || r.json(t)["gitVersion"] == nil {
		t.Errorf("GET /version answered %d: %s", r.status, r.body)
	}
	if r := s.call(http.MethodGet, "/readyz", nil); r.status != http.StatusOK || string(r.body) != "ok" {
		t.Errorf("GET /readyz answered %d %q", r.status, r.body)
	}
	list := s.call(http.MethodGet, podPath, nil).json(t)
	if list["kind"] != "PodList" || len(list["items"].([]any)) != 0 {
		t.Fatalf("an empty list is not an empty PodList: %v", list)
	}
	w := s.watch(podPath + "?watch=true&resourceVersion=" + str(path(list, "metadata", "resourceVersion")))
	s.call(http.MethodPost, podPath, pod("acme-example-pod"))
	if ev := w.mustNext(); ev.Type != "ADDED" || ev.Object["kind"] != "Pod" {
		t.Fatalf("watch delivered %s of %v", ev.Type, ev.Object["kind"])
	}
}

func TestPodDeleteAnswersWithTheDeletedPod(t *testing.T) {
	t.Parallel()
	s := newRig(t, 0).open("pod-delete-returns-pod")
	created := s.call(http.MethodPost, podPath, pod("acme-example-pod")).json(t)
	if str(path(created, "kind")) != "Pod" {
		t.Fatalf("create did not store a Pod: %v", created)
	}
	del := s.call(http.MethodDelete, podPath+"/acme-example-pod", nil)
	if del.status != http.StatusOK {
		t.Fatalf("delete answered %d, want 200: %s", del.status, del.body)
	}
	gone := del.json(t)
	if str(path(gone, "kind")) != "Pod" {
		t.Fatalf("delete answered a %s, want the deleted Pod: %s", str(path(gone, "kind")), del.body)
	}
	if str(path(gone, "metadata", "name")) != "acme-example-pod" {
		t.Fatalf("the deleted object is %q, want acme-example-pod", str(path(gone, "metadata", "name")))
	}
	if str(path(gone, "metadata", "uid")) == "" || str(path(gone, "metadata", "resourceVersion")) == "" {
		t.Fatalf("the deleted Pod lost its server fields: %v", gone)
	}
	if got := s.call(http.MethodGet, podPath+"/acme-example-pod", nil); got.status != http.StatusNotFound {
		t.Fatalf("a deleted pod answered %d, want 404", got.status)
	}
}

func TestDeleteAnswersStatusSuccessForConfigMapAndDeployment(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name        string
		createPath  string
		body        map[string]any
		deletePath  string
		wantDetails string
		wantGroup   string
	}{
		{
			name:        "configmap",
			createPath:  cmPath,
			body:        configMap("acme-example-cm", map[string]string{"k": "v"}),
			deletePath:  cmPath + "/acme-example-cm",
			wantDetails: "configmaps",
			wantGroup:   "",
		},
		{
			name:        "deployment",
			createPath:  depPath,
			body:        deployment("acme-example-web", 2),
			deletePath:  depPath + "/acme-example-web",
			wantDetails: "deployments",
			wantGroup:   "apps",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newRig(t, 0).open("delete-status-success-" + tc.name)
			if r := s.call(http.MethodPost, tc.createPath, tc.body); r.status != http.StatusCreated {
				t.Fatalf("create answered %d: %s", r.status, r.body)
			}
			del := s.call(http.MethodDelete, tc.deletePath, nil)
			if del.status != http.StatusOK {
				t.Fatalf("delete answered %d, want 200: %s", del.status, del.body)
			}
			got := del.json(t)
			if got["kind"] != "Status" || got["status"] != "Success" {
				t.Fatalf("delete answered %v, want a Status Success: %s", got, del.body)
			}
			if _, present := got["reason"]; present {
				t.Fatalf("the Status Success carries a reason key, want none: %v", got)
			}
			if _, present := got["message"]; present {
				t.Fatalf("the Status Success carries a message key, want none: %v", got)
			}
			details, _ := got["details"].(map[string]any)
			if details == nil || str(details["name"]) == "" || str(details["kind"]) != tc.wantDetails {
				t.Fatalf("the Status Success has no useful details: %v", got)
			}
			if tc.wantGroup == "" {
				if _, present := details["group"]; present {
					t.Fatalf("the Status Success details carry a group key, want none: %v", got)
				}
			} else if str(details["group"]) != tc.wantGroup {
				t.Fatalf("the Status Success details group is %q, want %q: %v", str(details["group"]), tc.wantGroup, got)
			}
			if str(details["uid"]) == "" {
				t.Fatalf("the Status Success details has no uid: %v", got)
			}
			if got := s.call(http.MethodGet, tc.deletePath, nil); got.status != http.StatusNotFound {
				t.Fatalf("a deleted object answered %d, want 404", got.status)
			}
		})
	}
}

func TestPodUpdateAcceptsOnlyTheMutableSpecFields(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name          string
		runID         string
		base          map[string]any // nil means a plain pod("acme-example-pod")
		mutate        func(obj map[string]any)
		want          int
		wantReason    string // "" skips the Status reason check; "Invalid" asserts 422 Invalid with cause FieldValueForbidden
		wantField     string // "" falls back to "spec"; the cause field the 422 is reported on
		wantMessage   string // "" skips the cause message check
		wantImage     string // "" skips the image check
		wantInitImage string // "" skips the init container image check
		wantTier      string // "" skips the metadata label check
	}{
		{
			name:  "a container image change is accepted 200",
			runID: "pod-update-image-change",
			mutate: func(obj map[string]any) {
				spec, _ := path(obj, "spec").(map[string]any)
				containers, _ := spec["containers"].([]any)
				containers[0].(map[string]any)["image"] = "registry.invalid/acme-example-app:2"
			},
			want:      http.StatusOK,
			wantImage: "registry.invalid/acme-example-app:2",
		},
		{
			name:  "an activeDeadlineSeconds change is accepted 200",
			runID: "pod-update-active-deadline-seconds",
			mutate: func(obj map[string]any) {
				spec, _ := path(obj, "spec").(map[string]any)
				spec["activeDeadlineSeconds"] = int64(300)
			},
			want: http.StatusOK,
		},
		{
			name:  "a metadata-only update still succeeds",
			runID: "pod-update-metadata-only",
			mutate: func(obj map[string]any) {
				meta, _ := path(obj, "metadata").(map[string]any)
				meta["labels"] = map[string]any{"tier": "gold"}
			},
			want:     http.StatusOK,
			wantTier: "gold",
		},
		{
			name:  "an immutable spec change is refused 422 Invalid",
			runID: "pod-update-immutable-spec",
			mutate: func(obj map[string]any) {
				spec, _ := path(obj, "spec").(map[string]any)
				spec["nodeName"] = "acme-example-node-1"
			},
			want:        http.StatusUnprocessableEntity,
			wantReason:  "Invalid",
			wantField:   "spec",
			wantMessage: "Forbidden: pod updates may not change fields other than spec.containers[*].image, spec.initContainers[*].image, spec.activeDeadlineSeconds, spec.tolerations (additions) and spec.terminationGracePeriodSeconds",
		},
		{
			name:  "an init container image change is accepted 200",
			runID: "pod-update-init-container-image",
			base: map[string]any{
				"apiVersion": "v1", "kind": "Pod", "metadata": map[string]any{"name": "acme-example-pod"},
				"spec": map[string]any{
					"containers":     []any{map[string]any{"name": "app", "image": "registry.invalid/acme-example-app:1"}},
					"initContainers": []any{map[string]any{"name": "init", "image": "registry.invalid/acme-example-init:1"}},
				},
			},
			mutate: func(obj map[string]any) {
				spec, _ := path(obj, "spec").(map[string]any)
				initContainers, _ := spec["initContainers"].([]any)
				initContainers[0].(map[string]any)["image"] = "registry.invalid/acme-example-init:2"
			},
			want:          http.StatusOK,
			wantInitImage: "registry.invalid/acme-example-init:2",
		},
		{
			name:  "a terminationGracePeriodSeconds change is accepted 200",
			runID: "pod-update-termination-grace-period-seconds",
			mutate: func(obj map[string]any) {
				spec, _ := path(obj, "spec").(map[string]any)
				spec["terminationGracePeriodSeconds"] = int64(300)
			},
			want: http.StatusOK,
		},
		{
			name:  "a tolerations addition is accepted 200",
			runID: "pod-update-tolerations-addition",
			mutate: func(obj map[string]any) {
				spec, _ := path(obj, "spec").(map[string]any)
				spec["tolerations"] = []any{map[string]any{"key": "acme-example-key"}}
			},
			want: http.StatusOK,
		},
		{
			name:  "a toleration removal is refused 422 Invalid",
			runID: "pod-update-tolerations-removal",
			base: map[string]any{
				"apiVersion": "v1", "kind": "Pod", "metadata": map[string]any{"name": "acme-example-pod"},
				"spec": map[string]any{
					"containers": []any{map[string]any{"name": "app", "image": "registry.invalid/acme-example-app:1"}},
					"tolerations": []any{
						map[string]any{"key": "acme-example-key", "effect": "NoSchedule"},
					},
				},
			},
			mutate: func(obj map[string]any) {
				spec, _ := path(obj, "spec").(map[string]any)
				spec["tolerations"] = []any{}
			},
			want:       http.StatusUnprocessableEntity,
			wantReason: "Invalid",
			wantField:  "spec.tolerations",
		},
		{
			name:  "a toleration effect edit is refused 422 Invalid",
			runID: "pod-update-tolerations-edit",
			base: map[string]any{
				"apiVersion": "v1", "kind": "Pod", "metadata": map[string]any{"name": "acme-example-pod"},
				"spec": map[string]any{
					"containers": []any{map[string]any{"name": "app", "image": "registry.invalid/acme-example-app:1"}},
					"tolerations": []any{
						map[string]any{"key": "acme-example-key", "effect": "NoSchedule"},
					},
				},
			},
			mutate: func(obj map[string]any) {
				spec, _ := path(obj, "spec").(map[string]any)
				tols, _ := spec["tolerations"].([]any)
				tols[0].(map[string]any)["effect"] = "PreferNoSchedule"
				spec["tolerations"] = tols
			},
			want:       http.StatusUnprocessableEntity,
			wantReason: "Invalid",
			wantField:  "spec.tolerations",
		},
		{
			name:  "a toleration inserted before an existing one is accepted 200",
			runID: "pod-update-tolerations-insert-before",
			base: map[string]any{
				"apiVersion": "v1", "kind": "Pod", "metadata": map[string]any{"name": "acme-example-pod"},
				"spec": map[string]any{
					"containers": []any{map[string]any{"name": "app", "image": "registry.invalid/acme-example-app:1"}},
					"tolerations": []any{
						map[string]any{"key": "acme-example-existing", "effect": "NoSchedule"},
					},
				},
			},
			mutate: func(obj map[string]any) {
				spec, _ := path(obj, "spec").(map[string]any)
				spec["tolerations"] = []any{
					map[string]any{"key": "acme-example-added", "effect": "PreferNoSchedule"},
					map[string]any{"key": "acme-example-existing", "effect": "NoSchedule"},
				}
			},
			want: http.StatusOK,
		},
		{
			name:  "a tolerationSeconds change is accepted 200",
			runID: "pod-update-tolerations-seconds",
			base: map[string]any{
				"apiVersion": "v1", "kind": "Pod", "metadata": map[string]any{"name": "acme-example-pod"},
				"spec": map[string]any{
					"containers": []any{map[string]any{"name": "app", "image": "registry.invalid/acme-example-app:1"}},
					"tolerations": []any{
						map[string]any{"key": "acme-example-key", "effect": "NoExecute", "tolerationSeconds": int64(300)},
					},
				},
			},
			mutate: func(obj map[string]any) {
				spec, _ := path(obj, "spec").(map[string]any)
				tols, _ := spec["tolerations"].([]any)
				tols[0].(map[string]any)["tolerationSeconds"] = int64(600)
				spec["tolerations"] = tols
			},
			want: http.StatusOK,
		},
		{
			name:  "a toleration gaining a field is refused 422 Invalid",
			runID: "pod-update-tolerations-gains-field",
			base: map[string]any{
				"apiVersion": "v1", "kind": "Pod", "metadata": map[string]any{"name": "acme-example-pod"},
				"spec": map[string]any{
					"containers": []any{map[string]any{"name": "app", "image": "registry.invalid/acme-example-app:1"}},
					"tolerations": []any{
						map[string]any{"key": "acme-example-key", "effect": "NoSchedule"},
					},
				},
			},
			mutate: func(obj map[string]any) {
				spec, _ := path(obj, "spec").(map[string]any)
				tols, _ := spec["tolerations"].([]any)
				tols[0].(map[string]any)["operator"] = "Exists"
				spec["tolerations"] = tols
			},
			want:       http.StatusUnprocessableEntity,
			wantReason: "Invalid",
			wantField:  "spec.tolerations",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newRig(t, 0).open(tc.runID)
			baseBody := pod("acme-example-pod")
			if tc.base != nil {
				baseBody = tc.base
			}
			base := s.call(http.MethodPost, podPath, baseBody).json(t)
			obj := deepCopy(base)
			tc.mutate(obj)
			r := s.call(http.MethodPut, podPath+"/acme-example-pod", obj)
			if r.status != tc.want {
				t.Fatalf("update answered %d, want %d: %s", r.status, tc.want, r.body)
			}
			if tc.wantReason != "" {
				got := r.json(t)
				if got["reason"] != tc.wantReason {
					t.Fatalf("update answered reason %q, want %q", got["reason"], tc.wantReason)
				}
				causes := path(got, "details", "causes").([]any)
				if len(causes) != 1 {
					t.Fatalf("the 422 has %d causes, want 1: %v", len(causes), got)
				}
				cause, _ := causes[0].(map[string]any)
				if str(cause["reason"]) != "FieldValueForbidden" {
					t.Fatalf("the cause is %q, want %q", str(cause["reason"]), "FieldValueForbidden")
				}
				wantField := tc.wantField
				if wantField == "" {
					wantField = "spec"
				}
				if str(cause["field"]) != wantField {
					t.Fatalf("the cause field is %q, want %q", str(cause["field"]), wantField)
				}
				if tc.wantMessage != "" && str(cause["message"]) != tc.wantMessage {
					t.Fatalf("the cause message is %q, want %q", str(cause["message"]), tc.wantMessage)
				}
				return
			}
			updated := r.json(t)
			if str(path(updated, "kind")) != "Pod" {
				t.Fatalf("update did not store a Pod: %v", updated)
			}
			if tc.wantImage != "" {
				containers := path(updated, "spec", "containers").([]any)
				if got := str(containers[0].(map[string]any)["image"]); got != tc.wantImage {
					t.Fatalf("the image is %q, want %q", got, tc.wantImage)
				}
			}
			if tc.wantInitImage != "" {
				initContainers := path(updated, "spec", "initContainers").([]any)
				if got := str(initContainers[0].(map[string]any)["image"]); got != tc.wantInitImage {
					t.Fatalf("the init container image is %q, want %q: %v", got, tc.wantInitImage, updated)
				}
			}
			if tc.wantTier != "" {
				if got := str(path(updated, "metadata", "labels", "tier")); got != tc.wantTier {
					t.Fatalf("the tier label is %q, want %q: %v", got, tc.wantTier, updated)
				}
			}
		})
	}
}

func TestCreateOfExistingNameAnswers409AlreadyExists(t *testing.T) {
	t.Parallel()
	s := newRig(t, 0).open("create-existing")
	if got := s.call(http.MethodPost, cmPath, configMap("acme-example-cm", nil)); got.status != http.StatusCreated {
		t.Fatalf("first create answered %d, want 201: %s", got.status, got.body)
	}
	second := s.call(http.MethodPost, cmPath, configMap("acme-example-cm", nil))
	if second.status != http.StatusConflict {
		t.Fatalf("create of an existing name answered %d, want 409: %s", second.status, second.body)
	}
	if got := second.json(t); got["reason"] != "AlreadyExists" {
		t.Fatalf("create of an existing name answered reason %q, want AlreadyExists: %s", got["reason"], second.body)
	}
}

func TestUpdateOfMissingObjectAnswers404NotFound(t *testing.T) {
	t.Parallel()
	s := newRig(t, 0).open("update-missing")
	obj := configMap("acme-example-cm", nil)
	r := s.call(http.MethodPut, cmPath+"/acme-example-cm", obj)
	if r.status != http.StatusNotFound {
		t.Fatalf("update of a missing object answered %d, want 404: %s", r.status, r.body)
	}
	if got := r.json(t); got["reason"] != "NotFound" {
		t.Fatalf("update of a missing object answered reason %q, want NotFound: %s", got["reason"], r.body)
	}
}

func TestCreateCarryingResourceVersionIsRefused(t *testing.T) {
	t.Parallel()
	s := newRig(t, 0).open("create-with-rv")
	obj := configMap("acme-example-cm", nil)
	path(obj, "metadata").(map[string]any)["resourceVersion"] = "5"
	r := s.call(http.MethodPost, cmPath, obj)
	if r.status != http.StatusInternalServerError {
		t.Fatalf("create carrying metadata.resourceVersion answered %d, want 500: %s", r.status, r.body)
	}
	got := r.json(t)
	if got["status"] != "Failure" {
		t.Fatalf("create carrying metadata.resourceVersion answered status %q, want Failure: %s", got["status"], r.body)
	}
	// metav1.StatusReasonUnknown's string value is "" and, like upstream (metav1.Status.Reason is
	// json:"reason,omitempty"), an empty reason is omitted from the body entirely:
	// kubernetes/kubernetes 22faa13ad67e6d20270977dd8e2c2da54ee992e9,
	// staging/src/k8s.io/apimachinery/pkg/apis/meta/v1/types.go.
	if strings.Contains(string(r.body), `"reason"`) {
		t.Fatalf("create carrying metadata.resourceVersion answered with a reason key, want none (StatusReasonUnknown): %s", r.body)
	}
	if got["message"] != "resourceVersion should not be set on objects to be created" {
		t.Fatalf("create carrying metadata.resourceVersion answered message %q, want %q: %s", got["message"], "resourceVersion should not be set on objects to be created", r.body)
	}
	if _, has := got["details"]; has {
		t.Fatalf("create carrying metadata.resourceVersion answered with details, want none: %s", r.body)
	}
}

func TestCreateWithResourceVersionZeroIsAccepted(t *testing.T) {
	t.Parallel()
	s := newRig(t, 0).open("create-with-rv-zero")
	obj := configMap("acme-example-cm", nil)
	path(obj, "metadata").(map[string]any)["resourceVersion"] = "0"
	r := s.call(http.MethodPost, cmPath, obj)
	if r.status != http.StatusCreated {
		t.Fatalf("create carrying metadata.resourceVersion \"0\" answered %d, want 201: %s", r.status, r.body)
	}
	if got := str(path(r.json(t), "metadata", "resourceVersion")); got == "" {
		t.Fatalf("create carrying metadata.resourceVersion \"0\" was not assigned a server resourceVersion: %s", r.body)
	}
}

func TestCreateWithUnparseableResourceVersionIsCreated(t *testing.T) {
	t.Parallel()
	s := newRig(t, 0).open("create-with-rv-abc")
	obj := configMap("acme-example-cm", nil)
	path(obj, "metadata").(map[string]any)["resourceVersion"] = "abc"
	r := s.call(http.MethodPost, cmPath, obj)
	if r.status != http.StatusCreated {
		t.Fatalf("create carrying metadata.resourceVersion \"abc\" answered %d, want 201: %s", r.status, r.body)
	}
	got := str(path(r.json(t), "metadata", "resourceVersion"))
	if got == "" || got == "abc" {
		t.Fatalf("create carrying metadata.resourceVersion \"abc\" was not assigned a server resourceVersion: %s", r.body)
	}
}

func TestCreateWithResourceVersion00IsCreated(t *testing.T) {
	t.Parallel()
	s := newRig(t, 0).open("create-with-rv-00")
	obj := configMap("acme-example-cm", nil)
	path(obj, "metadata").(map[string]any)["resourceVersion"] = "00"
	r := s.call(http.MethodPost, cmPath, obj)
	if r.status != http.StatusCreated {
		t.Fatalf("create carrying metadata.resourceVersion \"00\" answered %d, want 201: %s", r.status, r.body)
	}
	got := str(path(r.json(t), "metadata", "resourceVersion"))
	if got == "" || got == "00" {
		t.Fatalf("create carrying metadata.resourceVersion \"00\" was not assigned a server resourceVersion: %s", r.body)
	}
}

func TestCreateWithNonZeroResourceVersionIsRefusedWithoutReason(t *testing.T) {
	t.Parallel()
	s := newRig(t, 0).open("create-with-rv-42")
	obj := configMap("acme-example-cm", nil)
	path(obj, "metadata").(map[string]any)["resourceVersion"] = "42"
	r := s.call(http.MethodPost, cmPath, obj)
	if r.status != http.StatusInternalServerError {
		t.Fatalf("create carrying metadata.resourceVersion \"42\" answered %d, want 500: %s", r.status, r.body)
	}
	got := r.json(t)
	if got["status"] != "Failure" {
		t.Fatalf("create carrying metadata.resourceVersion \"42\" answered status %q, want Failure: %s", got["status"], r.body)
	}
	if strings.Contains(string(r.body), `"reason"`) {
		t.Fatalf("create carrying metadata.resourceVersion \"42\" answered with a reason key, want none (StatusReasonUnknown is omitted): %s", r.body)
	}
	if got["message"] != "resourceVersion should not be set on objects to be created" {
		t.Fatalf("create carrying metadata.resourceVersion \"42\" answered message %q, want %q: %s", got["message"], "resourceVersion should not be set on objects to be created", r.body)
	}
	if _, has := got["details"]; has {
		t.Fatalf("create carrying metadata.resourceVersion \"42\" answered with details, want none: %s", r.body)
	}
}
