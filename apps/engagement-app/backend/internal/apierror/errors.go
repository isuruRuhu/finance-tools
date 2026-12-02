// Copyright (c) 2026 WSO2 LLC. (https://www.wso2.com).
//
// WSO2 LLC. licenses this file to you under the Apache License,
// Version 2.0 (the "License"); you may not use this file except
// in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing,
// software distributed under the License is distributed on an
// "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY
// KIND, either express or implied. See the License for the
// specific language governing permissions and limitations
// under the License.

// Package apierror provides shared HTTP error types and response helpers.
package apierror

import (
	"encoding/json"
	"fmt"
	"net/http"
)

// ErrorResponse is the JSON body returned for all error responses.
type ErrorResponse struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// ValidationError signals a caller-side input problem (HTTP 400).
type ValidationError struct{ Msg string }

func (e *ValidationError) Error() string { return e.Msg }

// NotFoundError signals the requested resource does not exist (HTTP 404).
type NotFoundError struct{ Msg string }

func (e *NotFoundError) Error() string { return e.Msg }

// ServiceUnavailableError signals a downstream dependency is temporarily unavailable (HTTP 503).
type ServiceUnavailableError struct{ Msg string }

func (e *ServiceUnavailableError) Error() string { return e.Msg }

// PreparingError signals figures still being prepared (HTTP 503, reason "preparing"); asking again later succeeds.
type PreparingError struct{ Msg string }

func (e *PreparingError) Error() string { return e.Msg }

// ConflictError signals a concurrent modification prevented the operation (HTTP 409). Reason, when set, is the
// stable machine-readable `reason` of the body.
type ConflictError struct{ Msg, Reason string }

func (e *ConflictError) Error() string { return e.Msg }

// WriteJSON writes an ErrorResponse JSON body with the given HTTP status code.
func WriteJSON(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(ErrorResponse{Code: status, Message: msg})
}

// WriteReason writes an ErrorResponse JSON body with a stable `reason` field.
func WriteReason(w http.ResponseWriter, status int, msg, reason string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(struct {
		ErrorResponse
		Reason string `json:"reason"`
	}{ErrorResponse{Code: status, Message: msg}, reason})
}

// WritePreparing writes the 503 of a PreparingError: the usual body plus "reason":"preparing" and Retry-After: 5.
func WritePreparing(w http.ResponseWriter, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Retry-After", "5")
	w.WriteHeader(http.StatusServiceUnavailable)
	_ = json.NewEncoder(w).Encode(struct {
		ErrorResponse
		Reason string `json:"reason"`
	}{ErrorResponse{Code: http.StatusServiceUnavailable, Message: msg}, "preparing"})
}

// UnauthorizedError signals a missing or invalid caller identity (HTTP 401).
type UnauthorizedError struct{ Msg string }

func (e *UnauthorizedError) Error() string { return e.Msg }

// ForbiddenError signals a caller who lacks the legacy privilege the action
// needs (HTTP 403).
type ForbiddenError struct{ Msg string }

func (e *ForbiddenError) Error() string { return e.Msg }

// UpstreamError is a failed call to a dependency (the Engagement Entity, the
// Sales Entity Service, the HR Entity). StatusCode is the dependency's HTTP
// status, or 0 when no response arrived. A 4xx is the caller's problem and is
// passed on with the dependency's message; anything else is an outage and is
// answered 503 without detail.
type UpstreamError struct {
	Service    string
	StatusCode int
	Msg        string
	// Reason is the stable machine-readable `reason` the dependency sent with its error, "" when it sent none.
	Reason string
}

func (e *UpstreamError) Error() string {
	if e.StatusCode == 0 {
		return e.Service + ": " + e.Msg
	}
	return fmt.Sprintf("%s: status %d: %s", e.Service, e.StatusCode, e.Msg)
}

// ClientError reports whether the dependency rejected the request itself
// (4xx), as opposed to failing.
func (e *UpstreamError) ClientError() bool {
	return e.StatusCode >= 400 && e.StatusCode < 500
}
