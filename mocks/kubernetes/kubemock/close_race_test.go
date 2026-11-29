package kubemock

import (
	"fmt"
	"net/http"
	"sync"
	"testing"
)

// Two DELETEs of one scope at the same moment must close it once: one 204, one 404, one scope.closed.
func TestTwoConcurrentClosesOfOneScopeCloseItOnce(t *testing.T) {
	const trials = 200
	r := newRig(t, 0)
	doubleCloses := 0
	for i := 0; i < trials; i++ {
		s := r.open(fmt.Sprintf("race-close-%03d", i))
		url := r.m.ControlURL() + controlBase + "/scopes/" + s.runID
		start := make(chan struct{})
		codes := make([]int, 2)
		var wg sync.WaitGroup
		for j := range codes {
			wg.Add(1)
			go func() {
				defer wg.Done()
				req, err := http.NewRequest(http.MethodDelete, url, nil)
				if err != nil {
					t.Errorf("request: %v", err)
					return
				}
				<-start
				resp, err := (&http.Client{Timeout: testWait}).Do(req)
				if err != nil {
					t.Errorf("trial %d: close: %v", i, err)
					return
				}
				_ = resp.Body.Close() // status only
				codes[j] = resp.StatusCode
			}()
		}
		close(start)
		wg.Wait()

		closed := 0
		for _, ev := range s.drainEvents() {
			if ev["kind"] == "scope.closed" {
				closed++
			}
		}
		if closed > 1 {
			doubleCloses++
		}
		ok, gone := 0, 0
		for _, c := range codes {
			switch c {
			case http.StatusNoContent:
				ok++
			case http.StatusNotFound:
				gone++
			}
		}
		if ok != 1 || gone != 1 || closed != 1 {
			t.Errorf("trial %d: answers %v (want one 204 and one 404), scope.closed events %d (want 1)", i, codes, closed)
		}
	}
	if doubleCloses > 0 {
		t.Errorf("%d of %d trials closed the scope twice", doubleCloses, trials)
	}
}
