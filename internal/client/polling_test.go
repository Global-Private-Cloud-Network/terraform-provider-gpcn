package client_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"terraform-provider-gpcn/internal/client"
	"terraform-provider-gpcn/internal/testutil"
)

const (
	pollTestJobID  = "job-1"
	pollTestAction = "Create GPCN Network"
)

// jobsServer answers every poll with the given body, and it counts the calls.
// A test can then prove the poller stopped instead of looping to its timeout.
func jobsServer(t *testing.T, body string) (*client.GpcnClient, *atomic.Int32) {
	t.Helper()

	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/resource/jobs/" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)

	cfg := client.DefaultConfig(server.URL, "test-key")
	cfg.MaxRetries = 0
	cfg.InitialRetryDelay = 0
	gpcnClient, err := client.NewGpcnClient(cfg)
	if err != nil {
		t.Fatalf("failed to create client: %v", err)
	}
	return gpcnClient, &calls
}

// fastPollingConfig keeps a test that does loop away from the ten minute
// production timeout.
func fastPollingConfig() *client.PollingConfig {
	return &client.PollingConfig{
		Timeout:         150 * time.Millisecond,
		InitialInterval: 10 * time.Millisecond,
		MaxInterval:     10 * time.Millisecond,
	}
}

// TestPollReportsJobErrorMessage proves the failure text comes from the job.
// The envelope message on the read path is always the same success sentence.
// A poller that reports it tells every user their job failed because progress
// was retrieved.
func TestPollReportsJobErrorMessage(t *testing.T) {
	t.Run("falls back to the job message", func(t *testing.T) {
		gpcnClient, _ := jobsServer(t, `{"success":true,"message":"Job progress retrieved successfully",`+
			`"data":{"jobs":[{"id":"job-1","stage":"failed","outcome":"failed","progress":60,`+
			`"message":"Provider refused the request","failureReason":null}],"notFound":[]}}`)

		_, err := client.PerformLongPollingWithConfig(gpcnClient, t.Context(), pollTestAction, pollTestJobID, fastPollingConfig())
		if err == nil {
			t.Fatal("expected a failed job to fail the poll, got nil")
		}
		if !strings.Contains(err.Error(), "Provider refused the request") {
			t.Errorf("error = %q, want it to carry the job message", err.Error())
		}
	})

	t.Run("falls back to the envelope message", func(t *testing.T) {
		gpcnClient, _ := jobsServer(t, `{"success":true,"message":"Job progress retrieved successfully",`+
			`"data":{"jobs":[{"id":"job-1","stage":"failed","outcome":"failed",`+
			`"message":null,"failureReason":null}],"notFound":[]}}`)

		_, err := client.PerformLongPollingWithConfig(gpcnClient, t.Context(), pollTestAction, pollTestJobID, fastPollingConfig())
		if err == nil {
			t.Fatal("expected a failed job to fail the poll, got nil")
		}
		if !strings.Contains(err.Error(), "Job progress retrieved successfully") {
			t.Errorf("error = %q, want the envelope message as the last resort", err.Error())
		}
	})
}

// TestPollFailsFastOnInvisibleJob proves an empty jobs array ends the poll.
// The array stays empty for a job the caller may never see. A poller that keeps
// asking only burns the timeout.
func TestPollFailsFastOnInvisibleJob(t *testing.T) {
	gpcnClient, calls := jobsServer(t, `{"success":true,"message":"Job progress retrieved successfully","data":{"jobs":[]}}`)

	_, err := client.PerformLongPollingWithConfig(gpcnClient, t.Context(), pollTestAction, pollTestJobID, fastPollingConfig())
	if err == nil {
		t.Fatal("expected an invisible job to fail the poll, got nil")
	}

	want := "job job-1 is not visible to this API key (it does not exist, belongs to another tenant, or was deleted)"
	if err.Error() != want {
		t.Errorf("error = %q, want %q", err.Error(), want)
	}
	if got := int(calls.Load()); got != 1 {
		t.Errorf("poll calls = %d, want exactly 1", got)
	}
}

// TestPollDecodesFractionalProgress proves a fractional percentage still
// decodes. An integer field rejects the whole envelope, and the poll then fails
// on a job that is healthy.
func TestPollDecodesFractionalProgress(t *testing.T) {
	gpcnClient, _ := jobsServer(t, `{"success":true,"message":"Job progress retrieved successfully",`+
		`"data":{"jobs":[{"id":"job-1","stage":"completed","outcome":"succeeded","progress":12.5,`+
		`"message":"Working","failureReason":null}],"notFound":[]}}`)

	response, err := client.PerformLongPollingWithConfig(gpcnClient, t.Context(), pollTestAction, pollTestJobID, fastPollingConfig())
	if err != nil {
		t.Fatalf("expected a fractional progress to decode, got: %v", err)
	}
	if got := response.Data.Jobs[0].Progress; got != 12.5 {
		t.Errorf("Progress = %v, want 12.5", got)
	}
}

// updatedJobsBody wraps one job in the batch read answer that carries notFound.
func updatedJobsBody(job string) string {
	return `{"success":true,"message":"Job progress retrieved successfully","data":{"jobs":[` + job + `],"notFound":[]}}`
}

// jobsSequenceServer answers the polls with the bodies in order, and it repeats
// the last body after that.
func jobsSequenceServer(t *testing.T, bodies ...string) (*client.GpcnClient, *atomic.Int32) {
	t.Helper()

	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/resource/jobs/" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		call := int(calls.Add(1))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(bodies[min(call, len(bodies))-1]))
	}))
	t.Cleanup(server.Close)

	cfg := client.DefaultConfig(server.URL, "test-key")
	cfg.MaxRetries = 0
	cfg.InitialRetryDelay = 0
	gpcnClient, err := client.NewGpcnClient(cfg)
	if err != nil {
		t.Fatalf("failed to create client: %v", err)
	}
	return gpcnClient, &calls
}

func millisecondPollingConfig() *client.PollingConfig {
	return &client.PollingConfig{
		Timeout:         5 * time.Second,
		InitialInterval: time.Millisecond,
		MaxInterval:     time.Millisecond,
	}
}

func decodeJob(t *testing.T, body string) client.JobResponse {
	t.Helper()

	var job client.JobResponse
	if err := json.Unmarshal([]byte(body), &job); err != nil {
		t.Fatalf("decode %s: %v", body, err)
	}
	return job
}

func stringPointer(value string) *string { return &value }

func TestJobResponseDecodesUpdatedFlatJob(t *testing.T) {
	tests := []struct {
		name string
		body string
		want client.JobResponse
	}{
		{
			name: "a running job",
			body: `{"id":"job-1","stage":"running","outcome":null,"progress":40,"message":"Creating the machine",` +
				`"failureReason":null,"resourceId":"vm-1"}`,
			want: client.JobResponse{
				JobID:      "job-1",
				Stage:      "running",
				Progress:   40,
				Message:    "Creating the machine",
				ResourceId: "vm-1",
			},
		},
		{
			name: "a failed job",
			body: `{"id":"job-1","stage":"failed","outcome":"failed","progress":60,"message":"Rolling back",` +
				`"failureReason":"capacity","resourceId":"vm-1"}`,
			want: client.JobResponse{
				JobID:         "job-1",
				Stage:         "failed",
				Progress:      60,
				Message:       "Rolling back",
				ResourceId:    "vm-1",
				Outcome:       stringPointer("failed"),
				FailureReason: "capacity",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if job := decodeJob(t, tt.body); !reflect.DeepEqual(job, tt.want) {
				t.Errorf("decoded job = %+v, want %+v", job, tt.want)
			}
		})
	}
}

func TestJobResponseDecodesUpdatedDispatchElement(t *testing.T) {
	const row = `{"id":"row-1","name":"x"}`

	tests := []struct {
		name           string
		jobResourceID  string
		wantResourceID string
	}{
		{name: "the job names no resource", jobResourceID: `null`, wantResourceID: "row-1"},
		{name: "the job names its resource", jobResourceID: `"job-row"`, wantResourceID: "job-row"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			job := decodeJob(t, `{"job":{"id":"job-1","stage":"queued","outcome":null,"progress":0,`+
				`"message":null,"failureReason":null,"resourceId":`+tt.jobResourceID+`},"resource":`+row+`}`)

			if job.JobID != "job-1" {
				t.Errorf("JobID = %q, want %q", job.JobID, "job-1")
			}
			if string(job.Resource) != row {
				t.Errorf("Resource = %s, want %s", job.Resource, row)
			}
			if job.ResourceId != tt.wantResourceID {
				t.Errorf("ResourceId = %q, want %q", job.ResourceId, tt.wantResourceID)
			}
		})
	}

	edges := []struct {
		name string
		body string
	}{
		{name: "a null resource", body: `{"job":{"id":"j1"},"resource":null}`},
		{name: "a null job reads as a flat job", body: `{"id":"j1","job":null}`},
		{name: "a string job reads as a flat job", body: `{"id":"j1","job":"str"}`},
	}

	for _, tt := range edges {
		t.Run(tt.name, func(t *testing.T) {
			want := client.JobResponse{JobID: "j1"}
			if job := decodeJob(t, tt.body); !reflect.DeepEqual(job, want) {
				t.Errorf("decoded job = %+v, want %+v", job, want)
			}
		})
	}
}

func TestSingularResponseReadsTheDispatchShape(t *testing.T) {
	tests := []struct {
		name           string
		body           string
		wantResourceID string
	}{
		{
			name: "updated",
			body: `{"success":true,"data":{"job":{"id":"j1","stage":"queued","outcome":null,"progress":0,` +
				`"resourceId":"r1"},"resource":{"id":"r1"}}}`,
			wantResourceID: "r1",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var response client.JobStatusSingularResponse
			if err := json.Unmarshal([]byte(tt.body), &response); err != nil {
				t.Fatalf("decode: %v", err)
			}
			if response.Data.JobID != "j1" {
				t.Errorf("Data.JobID = %q, want %q", response.Data.JobID, "j1")
			}
			if response.Data.ResourceId != tt.wantResourceID {
				t.Errorf("Data.ResourceId = %q, want %q", response.Data.ResourceId, tt.wantResourceID)
			}
		})
	}
}

func TestBatchDispatchReadsJobElements(t *testing.T) {
	tests := []struct {
		name           string
		body           string
		wantResourceID string
	}{
		{
			name:           "updated",
			body:           `{"data":{"jobs":[{"job":{"id":"j1","resourceId":"r1"},"resource":{"id":"r1"}}]}}`,
			wantResourceID: "r1",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var response client.JobStatusMultiResponse
			if err := json.Unmarshal([]byte(tt.body), &response); err != nil {
				t.Fatalf("decode: %v", err)
			}

			jobID, err := client.GetJobID(&response)
			if err != nil {
				t.Fatalf("GetJobID: %v", err)
			}
			if jobID != "j1" {
				t.Errorf("GetJobID = %q, want %q", jobID, "j1")
			}

			resourceID, err := client.GetJobResourceID(&response)
			if err != nil {
				t.Fatalf("GetJobResourceID: %v", err)
			}
			if resourceID != tt.wantResourceID {
				t.Errorf("GetJobResourceID = %q, want %q", resourceID, tt.wantResourceID)
			}
		})
	}
}

// The outcome fixtures quote the bytes the API sends.
//
//nolint:misspell // Byte-exact quotes of the wire value.
const (
	pollTestUpdatedCancelledJob = `{"id":"job-1","stage":"cancelled","outcome":"cancelled","progress":40,` +
		`"message":"Stopped by an administrator","failureReason":null,"resourceId":"vm-1"}`
	pollTestUpdatedAbandonedCancelStageJob = `{"id":"job-1","stage":"cancelled","outcome":"abandoned","progress":40,` +
		`"message":null,"failureReason":null,"resourceId":"vm-1"}`
)

func TestPollUpdatedOutcomes(t *testing.T) {
	const (
		runningJob = `{"id":"job-1","stage":"running","outcome":null,"progress":40,"message":"Working",` +
			`"failureReason":null,"resourceId":"vm-1"}`
		succeededJob = `{"id":"job-1","stage":"completed","outcome":"succeeded","progress":100,"message":"Done",` +
			`"failureReason":null,"resourceId":"vm-1"}`
		compensatingJob = `{"id":"job-1","stage":"compensating","outcome":null,"progress":60,"message":"Rolling back",` +
			`"failureReason":null,"resourceId":"vm-1"}`
		failedJob = `{"id":"job-1","stage":"failed","outcome":"failed","progress":60,"message":"Rolled back",` +
			`"failureReason":"No capacity in the data center","resourceId":"vm-1"}`
		abandonedFailStageJob = `{"id":"job-1","stage":"failed","outcome":"abandoned","progress":40,` +
			`"message":null,"failureReason":null,"resourceId":"vm-1"}`
		exoticJob = `{"id":"job-1","stage":"failed","outcome":"exotic","progress":40,` +
			`"message":null,"failureReason":null,"resourceId":"vm-1"}`
	)

	abandoned := fmt.Sprintf(client.ErrJobAbandoned, pollTestJobID, pollTestAction)

	tests := []struct {
		name         string
		bodies       []string
		wantIs       error
		wantText     string
		wantSuffix   string
		wantContains string
		wantCalls    int
	}{
		{
			name:      "a live job that then succeeds",
			bodies:    []string{updatedJobsBody(runningJob), updatedJobsBody(succeededJob)},
			wantCalls: 2,
		},
		{
			name:       "a compensating job that then fails",
			bodies:     []string{updatedJobsBody(compensatingJob), updatedJobsBody(failedJob)},
			wantIs:     client.ErrJobFailed,
			wantSuffix: "No capacity in the data center",
			wantCalls:  2,
		},
		{
			name:      "a job the platform stopped",
			bodies:    []string{updatedJobsBody(pollTestUpdatedCancelledJob)},
			wantIs:    client.ErrJobCancelledByPlatform,
			wantText:  fmt.Sprintf(client.ErrJobCancelled, pollTestJobID, pollTestAction),
			wantCalls: 1,
		},
		{
			name:      "an abandoned job in the cancel stage",
			bodies:    []string{updatedJobsBody(pollTestUpdatedAbandonedCancelStageJob)},
			wantIs:    client.ErrJobCancelledByPlatform,
			wantText:  abandoned,
			wantCalls: 1,
		},
		{
			name:      "an abandoned job in the failed stage",
			bodies:    []string{updatedJobsBody(abandonedFailStageJob)},
			wantIs:    client.ErrJobCancelledByPlatform,
			wantText:  abandoned,
			wantCalls: 1,
		},
		{
			name:         "an outcome this provider does not know",
			bodies:       []string{updatedJobsBody(exoticJob)},
			wantIs:       client.ErrJobFailed,
			wantContains: fmt.Sprintf(client.ErrDetailUnknownOutcome, "exotic"),
			wantCalls:    1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gpcnClient, calls := jobsSequenceServer(t, tt.bodies...)

			response, err := client.PerformLongPollingWithConfig(gpcnClient, t.Context(), pollTestAction, pollTestJobID, millisecondPollingConfig())

			if got := int(calls.Load()); got != tt.wantCalls {
				t.Errorf("poll calls = %d, want %d", got, tt.wantCalls)
			}
			if tt.wantIs == nil {
				if err != nil {
					t.Fatalf("expected success, got: %v", err)
				}
				if response == nil || len(response.Data.Jobs) != 1 {
					t.Fatalf("response = %+v, want the job", response)
				}
				return
			}
			if err == nil {
				t.Fatal("expected an error, got nil")
			}
			if !errors.Is(err, tt.wantIs) {
				t.Errorf("errors.Is(%v, %v) = false, want true", err, tt.wantIs)
			}
			if errors.Is(tt.wantIs, client.ErrJobCancelledByPlatform) && errors.Is(err, client.ErrJobFailed) {
				t.Errorf("a platform-stopped job must not match ErrJobFailed")
			}
			if tt.wantText != "" && err.Error() != tt.wantText {
				t.Errorf("error = %q, want %q", err.Error(), tt.wantText)
			}
			if tt.wantSuffix != "" && !strings.HasSuffix(err.Error(), tt.wantSuffix) {
				t.Errorf("error = %q, want it to end with %q", err.Error(), tt.wantSuffix)
			}
			if tt.wantContains != "" && !strings.Contains(err.Error(), tt.wantContains) {
				t.Errorf("error = %q, want it to contain %q", err.Error(), tt.wantContains)
			}
		})
	}
}

func TestPollFailureDetailPrefersFailureReason(t *testing.T) {
	tests := []struct {
		name       string
		body       string
		wantDetail string
	}{
		{
			name: "a failed job",
			body: updatedJobsBody(`{"id":"job-1","stage":"failed","outcome":"failed","message":"C",` +
				`"failureReason":"A"}`),
			wantDetail: "A",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gpcnClient, _ := jobsSequenceServer(t, tt.body)

			_, err := client.PerformLongPollingWithConfig(gpcnClient, t.Context(), pollTestAction, pollTestJobID, millisecondPollingConfig())
			if err == nil {
				t.Fatal("expected a failed job to fail the poll, got nil")
			}
			want := fmt.Sprintf("job %s for action %q: %v: %s", pollTestJobID, pollTestAction, client.ErrJobFailed, tt.wantDetail)
			if err.Error() != want {
				t.Errorf("error = %q, want %q", err.Error(), want)
			}
		})
	}
}

func TestPollRefusesEmptyJobID(t *testing.T) {
	gpcnClient, calls := jobsServer(t, updatedJobsBody(`{"id":"job-1","stage":"running","outcome":null}`))

	config := &client.PollingConfig{
		Timeout:         50 * time.Millisecond,
		InitialInterval: time.Millisecond,
		MaxInterval:     time.Millisecond,
	}
	_, err := client.PerformLongPollingWithConfig(gpcnClient, t.Context(), pollTestAction, "", config)
	if !errors.Is(err, client.ErrNoJobID) {
		t.Errorf("error = %v, want ErrNoJobID", err)
	}
	if got := int(calls.Load()); got != 0 {
		t.Errorf("poll calls = %d, want 0", got)
	}
}

func TestPollReturnsAtOnceWhenContextIsCancelled(t *testing.T) {
	var calls atomic.Int32
	body := updatedJobsBody(`{"id":"job-1","stage":"running","outcome":null}`)
	server, httpClient := testutil.SetupMockServer(testutil.MockServerConfig{
		T: t,
		Handler: func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(body))
		},
	})
	defer server.Close()
	answered := make(chan struct{}, 1)
	httpClient.Transport = &answeredTransport{base: httpClient.Transport, answered: answered}
	gpcnClient := client.NewGpcnClientFromHTTPClient(httpClient)

	config := &client.PollingConfig{
		Timeout:         10 * time.Second,
		InitialInterval: 2 * time.Second,
		MaxInterval:     2 * time.Second,
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	start := time.Now()
	go cancelOnSignal(answered, cancel)
	_, err := client.PerformLongPollingWithConfig(gpcnClient, ctx, pollTestAction, "job-1", config)
	elapsed := time.Since(start)

	if !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want context.Canceled", err)
	}
	if want := "polling for job job-1 stopped: "; err == nil || !strings.HasPrefix(err.Error(), want) {
		t.Errorf("error = %v, want it to start with %q", err, want)
	}
	if elapsed >= 500*time.Millisecond {
		t.Errorf("poll returned after %s, want under 500ms", elapsed)
	}
	if got := int(calls.Load()); got != 1 {
		t.Errorf("poll calls = %d, want 1", got)
	}
}

// answeredTransport reads each answer to the end before it signals. A cancel
// after the signal then lands in the wait, not in the read.
type answeredTransport struct {
	base     http.RoundTripper
	answered chan struct{}
}

func (a *answeredTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := a.base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	body, err := io.ReadAll(resp.Body)
	closeErr := resp.Body.Close()
	if err = errors.Join(err, closeErr); err != nil {
		return nil, err
	}
	resp.Body = io.NopCloser(bytes.NewReader(body))
	signal(a.answered)
	return resp, nil
}

// A 404 from the jobs route belongs to the job read, not to the resource.
func TestPerformLongPollingJobReadNotFoundIsNotResourceNotFound(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/resource/jobs/" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"success":false,"message":"Route not found"}`))
	}))
	t.Cleanup(server.Close)

	cfg := client.DefaultConfig(server.URL, "test-key")
	cfg.MaxRetries = 0
	cfg.InitialRetryDelay = 0
	gpcnClient, err := client.NewGpcnClient(cfg)
	if err != nil {
		t.Fatalf("failed to create client: %v", err)
	}

	_, err = client.PerformLongPollingWithConfig(gpcnClient, t.Context(), pollTestAction, pollTestJobID, fastPollingConfig())
	if err == nil {
		t.Fatal("expected an error, got nil")
	}
	var httpErr *client.HTTPError
	if !errors.As(err, &httpErr) || httpErr.StatusCode != http.StatusNotFound {
		t.Fatalf("errors.As(*HTTPError) = %v, want status 404 (err = %v)", httpErr, err)
	}
	if !errors.Is(err, client.ErrJobReadFailed) {
		t.Errorf("errors.Is(err, ErrJobReadFailed) = false, want true (err = %v)", err)
	}
	if client.IsNotFound(err) {
		t.Errorf("IsNotFound(%v) = true, want false", err)
	}
	want := "polling for job " + pollTestJobID + " failed: job status request failed: HTTP 404: Route not found"
	if err.Error() != want {
		t.Errorf("error text = %q, want %q", err.Error(), want)
	}
}
