package kubemock

import (
	"net/http"
	"strings"
	"testing"
)

// canaryValue is a distinctive synthetic value carried by non-secret-named fields only:
// a configmap data value, labels and annotations, a label selector value, a container
// image and a non-secret request header. It names nothing real and appears nowhere else
// in the mock or its fixtures. The image canary guards a future site: requestLine
// carries no image today.
const canaryValue = "acme-example-canary-value-4b7e91a3"

func canaryConfigMap() map[string]any {
	return map[string]any{
		"apiVersion": "v1", "kind": "ConfigMap",
		"metadata": map[string]any{
			"name": "acme-example-canary-cm",
			// the canary rides a label and an annotation, so a mutant
			// that logs label or annotation values turns this test red.
			"labels":      map[string]any{"tier": canaryValue},
			"annotations": map[string]any{"acme-example.io/note": canaryValue},
		},
		"data": map[string]any{"color": canaryValue},
	}
}

func canaryPod() map[string]any {
	return map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]any{
			"name": "acme-example-canary-pod",
			// the canary rides a label and an annotation on every
			// created object.
			"labels":      map[string]any{"tier": canaryValue},
			"annotations": map[string]any{"acme-example.io/note": canaryValue},
		},
		"spec": map[string]any{
			"containers": []any{map[string]any{
				"name": "app",
				// the image canary guards a future site; requestLine
				// carries no image today, so nothing logs it yet.
				"image": "registry.invalid/acme-example-canary:" + canaryValue,
			}},
		},
	}
}

// TestNoNonSecretFieldValueReachesTheLogOrAnEvent drives requests whose non-secret
// fields carry the canary value and asserts it appears in no log line and in no
// published event. The redaction must not depend on a field's name being secret:
// the existing secret test only covers secret-named fields, so a mutant that logs
// the values of non-secret-named fields passes the existing tests.
// the canary rides metadata.labels and metadata.annotations of the
// created objects, so a mutant that logs label or annotation values turns this
// test red (the label selector already queries tier=<canary>).
// a non-secret request header carries the canary through the call
// variadic, so a mutant that logs non-secret header values turns this test red.
// a watch is opened on cmPath before the create and the delivered watch
// change (message.delivered) is part of the event check, so a mutant that
// delivers a value in a watch event turns this test red.
func TestNoNonSecretFieldValueReachesTheLogOrAnEvent(t *testing.T) {
	t.Parallel()
	r := newRig(t, 0)
	s := r.open("no-value-run")

	// open the watch before the create so the delivered watch change is
	// part of the event check (message.delivered is otherwise guarded only by
	// the secret test).
	w := s.watch(cmPath + "?watch=true")

	if got := s.call(http.MethodPost, cmPath, canaryConfigMap()); got.status != http.StatusCreated {
		t.Fatalf("create answered %d: %s", got.status, got.body)
	}
	// The create reaches the watch as one ADDED event.
	if ev := w.mustNext(); ev.Type != "ADDED" || ev.name() != "acme-example-canary-cm" {
		t.Fatalf("watch delivered %s %q, want ADDED acme-example-canary-cm", ev.Type, ev.name())
	}

	if got := s.call(http.MethodGet, cmPath+"?labelSelector=tier%3D"+canaryValue, nil); got.status != http.StatusOK {
		t.Fatalf("list answered %d: %s", got.status, got.body)
	}
	// one non-secret header carries the canary through the variadic,
	// so a mutant that logs non-secret header values turns this test red.
	if got := s.call(http.MethodPost, podPath, canaryPod(), "X-Acme-Example", canaryValue); got.status != http.StatusCreated {
		t.Fatalf("create answered %d: %s", got.status, got.body)
	}

	log := r.log.String()
	// Positive evidence: the calls really reached the log, so a silent log would
	// not pass the leak check for the wrong reason.
	for _, want := range []string{"POST " + cmPath, "GET " + cmPath, "POST " + podPath} {
		if !strings.Contains(log, want) {
			t.Fatalf("the log lacks %q, so a clean leak check would prove nothing:\n%s", want, log)
		}
	}
	if strings.Contains(log, canaryValue) {
		t.Fatalf("the canary value reached the log:\n%s", log)
	}

	// Collect every event without discarding any, so the request and response events
	// of the creates are checked as well as the delivered watch change.
	collected, ok := s.eventsUntil(kindIs("message.delivered"))
	if !ok {
		t.Fatal("no message.delivered event for the delivered watch change")
	}
	// The delivered watch change is reported as a message.delivered event whose
	// payload carries only safe fields, so a mutant that delivers a value in a
	// watch event turns this test red.
	if delivered := collected[len(collected)-1]; strings.Contains(toJSONString(delivered), canaryValue) {
		t.Fatalf("a delivered watch event carries the canary: %v", delivered)
	}
	collected = append(collected, s.drainEvents()...)

	var events strings.Builder
	for _, e := range collected {
		events.WriteString(toJSONString(e))
	}
	if events.Len() == 0 {
		t.Fatal("no events were captured, so the event check would prove nothing")
	}
	if strings.Contains(events.String(), canaryValue) {
		t.Fatalf("the canary value reached an event:\n%s", events.String())
	}
}
