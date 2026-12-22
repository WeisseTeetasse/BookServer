package api

import (
	"errors"
	"net/http"

	"bookserver/internal/highlights"
	"bookserver/internal/readertype"
)

// readerStatus is the answer to an error of the web reader's calls.
func readerStatus(err error) (int, bool) {
	switch {
	case errors.Is(err, readertype.ErrNotBuilt):
		return http.StatusNotImplemented, true
	case errors.Is(err, readertype.ErrNotFound), errors.Is(err, highlights.ErrNotFound):
		return http.StatusNotFound, true
	case errors.Is(err, readertype.ErrInvalid):
		return http.StatusBadRequest, true
	case errors.Is(err, readertype.ErrConflict):
		return http.StatusConflict, true
	}
	return 0, false
}
