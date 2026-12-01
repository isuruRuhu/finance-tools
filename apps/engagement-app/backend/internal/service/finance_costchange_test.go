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
	"errors"
	"testing"

	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/clients/engagemententity"
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/domain"
)

type failAddEntity struct{ addEntity }

func (failAddEntity) FinanceAddInvoices(context.Context, string,
	engagemententity.FinanceInvoicesCreate) ([]engagemententity.FinanceInvoice, error) {
	return nil, errors.New("entity down")
}

func TestFinanceCostWritesRunTheCostChangeHook(t *testing.T) {
	ctx := context.Background()
	rows := []domain.InvoiceCreate{{InvoiceNumber: "A1", Month: "Nov", CostType: "Air Ticket", Amount: 10,
		Currency: "USD"}}

	// Invoice add calls the hook; a failed add does not.
	s, _ := newFin(&finEntity{trip: openTrip()}, nil)
	n := 0
	s.OnCostChange = func() { n++ }
	s.entity = addEntity{&finEntity{trip: openTrip()}}
	if _, err := s.AddInvoices(ctx, perms("a@wso2.com", 31), job, rows); err != nil || n != 1 {
		t.Fatalf("invoice add: err %v, hook calls %d", err, n)
	}
	s.entity = failAddEntity{addEntity{&finEntity{trip: openTrip()}}}
	if _, err := s.AddInvoices(ctx, perms("a@wso2.com", 31), job, rows); err == nil || n != 1 {
		t.Fatalf("failed invoice add: err %v, hook calls %d", err, n)
	}

	// Payment add calls the hook; a refused add does not.
	e := &finEntity{trip: openTrip(), subsidiary: "LKR",
		basis: engagemententity.FinancePaymentBasis{PaymentCount: 2,
			PerDiemTotals: []engagemententity.FinancePerDiemTotal{{Currency: "GBP", TotalAmount: 700}}}}
	s, _ = newFin(e, &finFX{})
	n = 0
	s.OnCostChange = func() { n++ }
	if _, err := s.AddPayment(ctx, perms("f@wso2.com", 43), job, 100000); err == nil || n != 0 {
		t.Fatalf("refused payment add: err %v, hook calls %d", err, n)
	}
	if _, err := s.AddPayment(ctx, perms("f@wso2.com", 43), job, 100); err != nil || n != 1 {
		t.Fatalf("payment add: err %v, hook calls %d", err, n)
	}

	// Payment push calls the hook.
	pe := &finEntity{payment: engagemententity.FinancePayment{PerDiemNumber: job + "-001", JobNumber: job,
		NSStatus: fsp("Pending"), TravelStatus: fsp("In Progress"), TravellerEmail: fsp("jane@wso2.com"), PaymentAmount: new(float64)}}
	s, _ = newFin(pe, nil)
	n = 0
	s.OnCostChange = func() { n++ }
	if res, err := s.PushPayments(ctx, perms("f@wso2.com", 40),
		[]string{job + "-001"}); err != nil || !res.Results[0].OK || n != 1 {
		t.Fatalf("payment push: %+v, %v, hook calls %d", res, err, n)
	}

	// No hook set: nothing to call, nothing breaks.
	s.OnCostChange = nil
	if _, err := s.PushPayments(ctx, perms("f@wso2.com", 40), []string{job + "-001"}); err != nil {
		t.Fatal(err)
	}
}
