package client

import "errors"

// Polling errors
var (
	ErrLongPollingTimeout = errors.New("after polling timeout, the job status was still not completed")
	ErrJobFailed          = errors.New("job operation failed, please check parameters and retry operation")
	ErrEmptyJobsResponse  = errors.New("API returned empty jobs array in response")
	ErrNoJobID            = errors.New("the API accepted the request but its answer carried no job ID, so the provider cannot follow the job; the change may still be running")

	// ErrJobCancelledByPlatform matches, through errors.Is, the error of a job
	// that the platform stopped.
	ErrJobCancelledByPlatform = errors.New("job stopped by the platform")
	// ErrJobNotVisibleTarget matches, through errors.Is, the error of a job
	// that the batch read does not return.
	ErrJobNotVisibleTarget = errors.New("job not visible")
	// ErrHolderStillRunning matches, through errors.Is, the error of a holder
	// job that outlived the wait.
	ErrHolderStillRunning = errors.New("a job still holds the resource")
	// ErrHolderNotVisible matches, through errors.Is, the deadline error of a
	// holder job that the batch read does not return.
	ErrHolderNotVisible = errors.New("the holder job is not visible")
	// ErrBusyWaitExhausted matches every error that ends a busy wait. The last
	// send was refused busy, and no send followed. A cancel during a 429
	// backoff ends the same way: the API refused the last send.
	ErrBusyWaitExhausted = errors.New("the busy wait ran out")
	// ErrJobReadFailed matches, through errors.Is, every failed request to the
	// jobs route. A status in that error belongs to the job read, never to the
	// resource the job works on, so IsNotFound is false for it.
	ErrJobReadFailed = errors.New("the job read failed")
)

// jobCancelledError keeps the stopped-job sentence and matches
// ErrJobCancelledByPlatform.
type jobCancelledError struct {
	message string
}

func (e *jobCancelledError) Error() string { return e.message }

func (e *jobCancelledError) Is(target error) bool { return target == ErrJobCancelledByPlatform }

type jobNotVisibleError struct {
	message string
}

func (e *jobNotVisibleError) Error() string { return e.message }

func (e *jobNotVisibleError) Is(target error) bool { return target == ErrJobNotVisibleTarget }

type holderStillRunningError struct {
	message string
}

func (e *holderStillRunningError) Error() string { return e.message }

func (e *holderStillRunningError) Is(target error) bool {
	return target == ErrHolderStillRunning || target == ErrBusyWaitExhausted
}

type holderEndedAtDeadlineError struct {
	message string
}

func (e *holderEndedAtDeadlineError) Error() string { return e.message }

func (e *holderEndedAtDeadlineError) Is(target error) bool { return target == ErrBusyWaitExhausted }

type holderNotVisibleAtDeadlineError struct {
	message string
}

func (e *holderNotVisibleAtDeadlineError) Error() string { return e.message }

func (e *holderNotVisibleAtDeadlineError) Is(target error) bool {
	return target == ErrHolderNotVisible || target == ErrBusyWaitExhausted
}

type busyWaitError struct {
	cause error
}

func (e *busyWaitError) Error() string { return e.cause.Error() }

func (e *busyWaitError) Unwrap() error { return e.cause }

func (e *busyWaitError) Is(target error) bool { return target == ErrBusyWaitExhausted }

// jobReadError keeps the text of the failed job read and matches
// ErrJobReadFailed.
type jobReadError struct {
	cause error
}

func (e *jobReadError) Error() string { return e.cause.Error() }

func (e *jobReadError) Unwrap() error { return e.cause }

func (e *jobReadError) Is(target error) bool { return target == ErrJobReadFailed }

// Configuration errors
var (
	ErrMissingHost   = errors.New("missing required configuration: host")
	ErrMissingAPIKey = errors.New("missing required configuration: api_key")
)

// HTTP errors
var (
	ErrMaxRetriesExceeded = errors.New("maximum retry attempts exceeded")
)

// Each polling format renders the whole sentence. The job id and the action
// tell one stopped job from another.
const (
	//nolint:misspell // The platform spells the cancelled outcome this way, and the sentence quotes it.
	ErrJobCancelled  = "job %s for action %q was cancelled by the platform"
	ErrJobAbandoned  = "job %s for action %q was abandoned by the platform"
	ErrJobNotVisible = "job %s is not visible to this API key (it does not exist, belongs to another tenant, or was deleted)"

	ErrDetailUnknownOutcome     = "the job ended with outcome %q, which this provider version does not recognize"
	ErrFmtHolderStillRunning    = "job %s still holds this resource after %s; run the apply or destroy again once that job ends"
	ErrFmtHolderEndedAtDeadline = "job %s ended as the wait for it ran out after %s, so the provider did not send the request again; run the apply or destroy again"

	ErrFmtHolderNotVisibleAtDeadline = "the wait for job %s ran out after %s, and the job read does not return that job to this API key; run the apply or destroy again later"
)
