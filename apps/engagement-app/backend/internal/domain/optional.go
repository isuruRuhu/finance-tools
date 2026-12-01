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

package domain

import "encoding/json"

// Optional is a response field that exists only while a feature is on: left out of the JSON when it was never set
// (the feature is off, so the response is what it always was), and written as null or the value once it was
// (the feature is on). Use it with `omitzero`.
type Optional[T any] struct {
	// Value is what is written; nil is written as null.
	Value *T
	// Set says the field is present at all.
	Set bool
}

// Present is an Optional that is written: null for a nil v, else the value.
func Present[T any](v *T) Optional[T] { return Optional[T]{Value: v, Set: true} }

// IsZero is true for an Optional that was never set, which `omitzero` leaves out.
func (o Optional[T]) IsZero() bool { return !o.Set }

// MarshalJSON writes the value, or null.
func (o Optional[T]) MarshalJSON() ([]byte, error) {
	if o.Value == nil {
		return []byte("null"), nil
	}
	return json.Marshal(o.Value)
}
