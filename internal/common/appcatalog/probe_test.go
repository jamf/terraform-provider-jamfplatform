// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package appcatalog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jamf/jamfplatform-go-sdk/jamfplatform"
	"github.com/jamf/jamfplatform-go-sdk/jamfplatform/blueprints"
)

type probeServer struct {
	requests atomic.Int32
	deletes  atomic.Int32
	handle   func(apps []string, w http.ResponseWriter)
}

func (s *probeServer) client(t *testing.T) *blueprints.Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/auth/token":
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "t", "token_type": "Bearer", "expires_in": 3600})
		case r.Method == http.MethodDelete:
			s.deletes.Add(1)
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost:
			s.requests.Add(1)
			var body struct {
				Steps []struct {
					Components []struct {
						Identifier    string `json:"identifier"`
						Configuration struct {
							Apps []struct {
								AppID string `json:"appId"`
							} `json:"apps"`
						} `json:"configuration"`
					} `json:"components"`
				} `json:"steps"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decoding probe request: %v", err)
			}
			component := body.Steps[0].Components[0]
			if component.Identifier != ComponentIdentifier {
				t.Errorf("probe component = %q", component.Identifier)
			}
			ids := make([]string, 0, len(component.Configuration.Apps))
			for _, app := range component.Configuration.Apps {
				ids = append(ids, app.AppID)
			}
			s.handle(ids, w)
		}
	}))
	t.Cleanup(server.Close)
	return blueprints.New(jamfplatform.NewClient(server.URL, "id", "secret", jamfplatform.WithRetryPolicy(0, 0, 0)))
}

func notFoundBody(indexes ...int) string {
	errs := make([]string, 0, len(indexes))
	for _, i := range indexes {
		errs = append(errs, fmt.Sprintf(`{"code":"NOT_FOUND","field":"steps[0].components[0].configuration.apps[%d].appId","description":"app with requested ID does not exist in the system"}`, i))
	}
	return `{"httpStatus":400,"traceId":"x","errors":[` + strings.Join(errs, ",") + `]}`
}

func serverAnsweringFor(absent map[string]bool) *probeServer {
	s := &probeServer{}
	s.handle = func(apps []string, w http.ResponseWriter) {
		var missing []int
		for i, id := range apps {
			if absent[id] || id == sentinelID {
				missing = append(missing, i)
			}
		}
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(notFoundBody(missing...)))
	}
	return s
}

func TestProber_ReportsEachUnknownIDAttributedByIndex(t *testing.T) {
	s := serverAnsweringFor(map[string]bool{"0B1": true, "0B3": true})
	prober := NewProber(s.client(t))

	missing, err := prober.Missing(context.Background(), []string{"0A1", "0B1", "0A2", "0B3"})
	if err != nil {
		t.Fatalf("Missing: %v", err)
	}
	if len(missing) != 2 {
		t.Fatalf("missing = %v, want 0B1 and 0B3", missing)
	}
	for _, id := range []string{"0B1", "0B3"} {
		if _, ok := missing[id]; !ok {
			t.Errorf("%s not reported missing: %v", id, missing)
		}
	}
	if s.requests.Load() != 1 {
		t.Errorf("requests = %d, want one for the four ids", s.requests.Load())
	}
}

func TestProber_SendsTheSentinelLast(t *testing.T) {
	var sent []string
	s := &probeServer{}
	s.handle = func(apps []string, w http.ResponseWriter) {
		sent = apps
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(notFoundBody(len(apps) - 1)))
	}
	if _, err := NewProber(s.client(t)).Missing(context.Background(), []string{"0A1", "0A2"}); err != nil {
		t.Fatalf("Missing: %v", err)
	}
	if len(sent) != 3 || sent[0] != "0A1" || sent[1] != "0A2" || sent[2] != sentinelID {
		t.Errorf("sent = %v, want the ids then the sentinel", sent)
	}
}

func TestProber_SplitsMoreThanOneRequestHolds(t *testing.T) {
	s := serverAnsweringFor(nil)
	ids := make([]string, 0, 100)
	for i := range 100 {
		ids = append(ids, fmt.Sprintf("%03d", i))
	}

	missing, err := NewProber(s.client(t)).Missing(context.Background(), ids)
	if err != nil || len(missing) != 0 {
		t.Fatalf("Missing = %v, %v", missing, err)
	}
	if got := s.requests.Load(); got != 3 {
		t.Errorf("requests = %d, want 3 (39+39+22 ids, each with the sentinel)", got)
	}
}

func TestProber_RemembersAVerdictAndSkipsSettledIDs(t *testing.T) {
	s := serverAnsweringFor(map[string]bool{"0B1": true})
	prober := NewProber(s.client(t))

	for range 3 {
		missing, err := prober.Missing(context.Background(), []string{"0A1", "0B1"})
		if err != nil {
			t.Fatalf("Missing: %v", err)
		}
		if _, ok := missing["0B1"]; !ok || len(missing) != 1 {
			t.Fatalf("missing = %v", missing)
		}
	}
	if s.requests.Load() != 1 {
		t.Errorf("requests = %d, want the second and third answered from memory", s.requests.Load())
	}

	if _, err := prober.Missing(context.Background(), []string{"0A1", "0C1"}); err != nil {
		t.Fatalf("Missing: %v", err)
	}
	if s.requests.Load() != 2 {
		t.Errorf("requests = %d, want only the new id asked", s.requests.Load())
	}
}

func TestProber_AnAnswerWithoutTheSentinelIsUnusable(t *testing.T) {
	s := &probeServer{}
	s.handle = func(apps []string, w http.ResponseWriter) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(notFoundBody(0)))
	}
	prober := NewProber(s.client(t))

	missing, err := prober.Missing(context.Background(), []string{"0A1", "0A2"})
	if !errors.Is(err, ErrProbeUnusable) {
		t.Fatalf("want ErrProbeUnusable, got %v", err)
	}
	if len(missing) != 0 {
		t.Errorf("an unusable answer must not report anything missing, got %v", missing)
	}
	if _, settled := prober.known["0A1"]; settled {
		t.Error("an unusable answer must not be remembered")
	}
}

func TestProber_ANon400AndATransportFailureAreUnusable(t *testing.T) {
	for _, status := range []int{http.StatusForbidden, http.StatusInternalServerError} {
		s := &probeServer{}
		s.handle = func(apps []string, w http.ResponseWriter) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"httpStatus":` + fmt.Sprint(status) + `,"errors":[]}`))
		}
		if _, err := NewProber(s.client(t)).Missing(context.Background(), []string{"0A1"}); !errors.Is(err, ErrProbeUnusable) {
			t.Errorf("status %d: want ErrProbeUnusable, got %v", status, err)
		}
	}
}

func TestProber_AnAcceptedRequestIsDeletedAndReportedUnusable(t *testing.T) {
	s := &probeServer{}
	s.handle = func(apps []string, w http.ResponseWriter) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"stored-by-mistake"}`))
	}

	_, err := NewProber(s.client(t)).Missing(context.Background(), []string{"0A1"})
	if !errors.Is(err, ErrProbeUnusable) {
		t.Fatalf("want ErrProbeUnusable, got %v", err)
	}
	if s.deletes.Load() != 1 {
		t.Errorf("deletes = %d, want the stored blueprint removed", s.deletes.Load())
	}
}

func TestProber_NilAndEmptyCheckNothing(t *testing.T) {
	var disabled *Prober
	if missing, err := disabled.Missing(context.Background(), []string{"0A1"}); err != nil || len(missing) != 0 {
		t.Errorf("a nil Prober: %v, %v", missing, err)
	}

	s := serverAnsweringFor(nil)
	if missing, err := NewProber(s.client(t)).Missing(context.Background(), nil); err != nil || len(missing) != 0 || s.requests.Load() != 0 {
		t.Errorf("no ids: %v, %v, %d requests", missing, err, s.requests.Load())
	}
}
