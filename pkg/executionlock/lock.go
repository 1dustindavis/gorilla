package executionlock

import "errors"

// ErrActive means another Gorilla process owns the same managed state.
var ErrActive = errors.New("another Gorilla managed execution is already active")
