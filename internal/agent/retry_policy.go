package agent

import (
	"encoding/json"
	"errors"
)

// The zero values preserve old configs, signed previews and config hashes.
// A delay cannot enable retries on its own.
type RetryCount int
type RetryDelay int

const maxRetries = 2
const maxDelay = 60

var (
	errRetryCount = errors.New("rate_limit_retries must be an integer from 0 to 2")
	errRetryDelay = errors.New("retry_delay_seconds must be an integer from 0 to 60")
)

func (n *RetryCount) UnmarshalJSON(data []byte) error {
	var v *int
	if json.Unmarshal(data, &v) != nil || v == nil || *v < 0 || *v > maxRetries {
		return errRetryCount
	}
	*n = RetryCount(*v)
	return nil
}

func (d *RetryDelay) UnmarshalJSON(data []byte) error {
	var v *int
	if json.Unmarshal(data, &v) != nil || v == nil || *v < 0 || *v > maxDelay {
		return errRetryDelay
	}
	*d = RetryDelay(*v)
	return nil
}

func (p Profile) ValidateRetries() error {
	if p.RateLimitRetries < 0 || p.RateLimitRetries > maxRetries {
		return errRetryCount
	}
	if p.RetryDelaySeconds < 0 || p.RetryDelaySeconds > maxDelay {
		return errRetryDelay
	}
	if p.RateLimitRetries == 0 && p.RetryDelaySeconds > 0 {
		return errors.New("retry_delay_seconds requires rate_limit_retries")
	}
	return nil
}

func (p Profile) TimeoutSeconds() int {
	if p.Timeout > 0 {
		return p.Timeout
	}
	return 180
}

func (p Profile) InitialRetrySeconds() int {
	if p.RateLimitRetries == 0 {
		return 0
	}
	if p.RetryDelaySeconds > 0 {
		return int(p.RetryDelaySeconds)
	}
	return 2
}
