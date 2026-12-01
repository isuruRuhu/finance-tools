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

package service

import (
	"context"
	"testing"
	"time"
)

// /user-info asks who owns a line and who leads: it answers from memory and never waits for the entity. With the
// entity blocked a cold snapshot answers false at once and the refresh runs behind the request; once it has
// finished the answers are true.
func TestUserInfoHooks_ABlockedEntityCannotDelayThem(t *testing.T) {
	f := newFlow(true, true)
	f.bf.leaders = []string{"lead1@wso2.com"}
	f.bf.readGate = make(chan struct{})
	done := make(chan [2]bool, 1)
	go func() {
		done <- [2]bool{f.bs.IsOwnerFromMemory(context.Background(), "owner1@wso2.com"),
			f.bs.IsLeaderFromMemory(context.Background(), "lead1@wso2.com")}
	}()
	select {
	case got := <-done:
		if got[0] || got[1] {
			t.Errorf("a cold snapshot must answer false, got %v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("/user-info waited for the entity")
	}
	close(f.bf.readGate)
	f.bs.wait()
	if !f.bs.IsOwnerFromMemory(context.Background(), "Owner1@wso2.com") || !f.bs.IsLeaderFromMemory(context.Background(),
		"lead1@wso2.com") ||
		f.bs.IsOwnerFromMemory(context.Background(), "stranger@wso2.com") {
		t.Error("the refreshed snapshot must answer from memory")
	}
}
