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
package repository

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/go-sql-driver/mysql"

	"github.com/wso2-open-operations/finance-tools/entity/engagement-entity/internal/apierror"
	"github.com/wso2-open-operations/finance-tools/entity/engagement-entity/internal/domain"
)

// withBudgetTables sets whether the budget tables exist for one test.
func withBudgetTables(t *testing.T, present bool) {
	t.Helper()
	was := HasBudgetTables()
	SetBudgetTables(present)
	t.Cleanup(func() { SetBudgetTables(was) })
}

func newBudgetRepo(t *testing.T, withExpense bool) (*budgetRepo, sqlmock.Sqlmock, sqlmock.Sqlmock) {
	t.Helper()
	tr, tm := mockDB(t)
	r := &budgetRepo{travel: tr}
	var em sqlmock.Sqlmock
	if withExpense {
		r.expense, em = mockDB(t)
	}
	return r, tm, em
}

func str(s string) *string { return &s }

// expectYearWithLines expects the roll-over check of a year that already has lines: nothing is copied.
func expectYearWithLines(tm sqlmock.Sqlmock, year int) {
	tm.ExpectBegin()
	tm.ExpectQuery(re("SELECT COUNT(*) FROM budget_line WHERE budget_year = ?")).WithArgs(year).
		WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(3))
	tm.ExpectCommit()
}

func TestDetectBudgetTables(t *testing.T) {
	db, mock := mockDB(t)
	count := func(n int) {
		mock.ExpectQuery(re("FROM information_schema.tables")).WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(n))
	}
	columns := func(n int) {
		mock.ExpectQuery(re("FROM information_schema.columns")).WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(n))
	}
	count(6)
	columns(budgetNeededColumnCount)
	if ok, err := DetectBudgetTables(context.Background(), db); err != nil || !ok {
		t.Fatalf("all tables and columns: %v, %v", ok, err)
	}
	count(5)
	if ok, err := DetectBudgetTables(context.Background(), db); err != nil || ok {
		t.Fatalf("a table missing: %v, %v", ok, err)
	}
	count(6)
	columns(budgetNeededColumnCount - 1)
	if ok, err := DetectBudgetTables(context.Background(), db); err != nil || ok {
		t.Fatalf("a column missing: %v, %v", ok, err)
	}
	wasTables := HasBudgetTables()
	SetBudgetTables(false)
	t.Cleanup(func() { SetBudgetTables(wasTables) })
	if HasBudgetTables() {
		t.Error("HasBudgetTables should follow SetBudgetTables")
	}
}

func TestBudgetCreateLine_InsertsActiveAndDuplicateIsConflict(t *testing.T) {
	r, tm, _ := newBudgetRepo(t, false)
	in := domain.BudgetLineCreateRequest{Year: 2027, Code: "X", FunctionName: "Sales", SubFunction: "X", AmountUSD: 10,
		SortOrder: 5, CreatedBy: "fin@example.com", HolderEmails: &[]string{"a@wso2.com", "b@wso2.com"}}
	tm.ExpectBegin()
	tm.ExpectQuery(re("SELECT COUNT(*) FROM budget_line WHERE budget_year = ?")).WithArgs(2027).
		WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(3))
	tm.ExpectExec(re("INSERT INTO budget_line (")).
		WithArgs(2027, "X", "Sales", "X", 10.0, "Active", 5, "fin@example.com").
		WillReturnResult(sqlmock.NewResult(7, 1))
	tm.ExpectExec(re("DELETE FROM budget_line_holder WHERE line_id = ?")).WithArgs(int64(7)).WillReturnResult(sqlmock.NewResult(0, 0))
	tm.ExpectExec(re("INSERT INTO budget_line_holder (line_id, email)")).WithArgs(int64(7),
		"a@wso2.com").WillReturnResult(sqlmock.NewResult(0, 1))
	tm.ExpectExec(re("INSERT INTO budget_line_holder (line_id, email)")).WithArgs(int64(7),
		"b@wso2.com").WillReturnResult(sqlmock.NewResult(0, 1))
	tm.ExpectCommit()
	id, err := r.CreateLine(context.Background(), in)
	if err != nil || id != 7 {
		t.Fatalf("id = %d, err = %v", id, err)
	}

	tm.ExpectBegin()
	tm.ExpectQuery(re("SELECT COUNT(*) FROM budget_line WHERE budget_year = ?")).WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(3))
	tm.ExpectExec(re("INSERT INTO budget_line (")).WillReturnError(&mysql.MySQLError{Number: 1062,
		Message: "Duplicate entry"})
	tm.ExpectRollback()
	_, err = r.CreateLine(context.Background(), in)
	var ce *apierror.ConflictError
	if !errors.As(err, &ce) {
		t.Fatalf("duplicate: err = %v, want ConflictError", err)
	}
}

// expectLineGuard expects the locking reads that check, at the end of an update, that a line requiring approval has an owner.
func expectLineGuard(tm sqlmock.Sqlmock, required bool, owners int) {
	tm.ExpectQuery(re("SELECT approval_required FROM budget_line WHERE id = ? FOR UPDATE")).WithArgs(7).
		WillReturnRows(sqlmock.NewRows([]string{"a"}).AddRow(required))
	tm.ExpectQuery(re("SELECT COUNT(*) FROM budget_line_holder WHERE line_id = ? FOR UPDATE")).WithArgs(7).
		WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(owners))
}

func TestBudgetUpdateAndRetireLine(t *testing.T) {
	r, tm, _ := newBudgetRepo(t, false)
	tm.ExpectBegin()
	tm.ExpectExec(re("UPDATE budget_line SET function_name = ?")).
		WithArgs("Sales", "EU", 75000.0, 40, "Active", "fin@example.com", 7).
		WillReturnResult(sqlmock.NewResult(0, 1))
	tm.ExpectExec(re("DELETE FROM budget_line_holder WHERE line_id = ?")).WithArgs(int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
	tm.ExpectExec(re("INSERT INTO budget_line_holder (line_id, email)")).WithArgs(int64(7),
		"r@wso2.com").WillReturnResult(sqlmock.NewResult(0, 1))
	expectLineGuard(tm, false, 1)
	tm.ExpectCommit()
	if err := r.UpdateLine(context.Background(), 7,
		domain.BudgetLineUpdateRequest{FunctionName: "Sales", SubFunction: "EU",
			HolderEmails: &[]string{"r@wso2.com"}, AmountUSD: 75000, SortOrder: 40, Status: "Active", UpdatedBy: "fin@example.com"}); err != nil {
		t.Fatal(err)
	}
	// Without holderEmails the holders are left alone.
	tm.ExpectBegin()
	tm.ExpectExec(re("UPDATE budget_line SET function_name = ?")).WillReturnResult(sqlmock.NewResult(0, 1))
	expectLineGuard(tm, false, 1)
	tm.ExpectCommit()
	if err := r.UpdateLine(context.Background(), 7,
		domain.BudgetLineUpdateRequest{FunctionName: "Sales", SubFunction: "EU",
			AmountUSD: 75000, Status: "Active"}); err != nil {
		t.Fatal(err)
	}
	// Retire is a soft delete: the row stays, trips keep the line.
	tm.ExpectBegin()
	tm.ExpectExec(re("UPDATE budget_line SET status = ?, updated_by = ?, updated_at = NOW() WHERE id = ?")).
		WithArgs("Retired", "fin@example.com", 7).WillReturnResult(sqlmock.NewResult(0, 1))
	tm.ExpectCommit()
	if err := r.RetireLine(context.Background(), 7, "fin@example.com"); err != nil {
		t.Fatal(err)
	}
}

func TestBudgetLines_FilterRetiredAndYear(t *testing.T) {
	r, tm, _ := newBudgetRepo(t, false)
	cols := []string{"id", "y", "code", "f", "s", "amt", "st", "so", "ub", "ua", "ap"}
	tm.ExpectQuery(re("WHERE 1 = 1 AND l.budget_year = ? AND l.status = ? ORDER BY l.sort_order, l.id")).
		WithArgs(2027, "Active").
		WillReturnRows(sqlmock.NewRows(cols).AddRow(7, 2027, "SALES_EU", "Sales", "EU", 75000.0, "Active", 40, nil, nil, 0))
	tm.ExpectQuery(re("FROM budget_line_holder WHERE line_id IN (?) ORDER BY line_id, email")).WithArgs(7).
		WillReturnRows(sqlmock.NewRows([]string{"line_id", "email"}).AddRow(7, "a@wso2.com").AddRow(7, "r@wso2.com"))
	lines, err := r.Lines(context.Background(), 2027, false)
	if err != nil || len(lines) != 1 || lines[0].Code != "SALES_EU" || len(lines[0].HolderEmails) != 2 || lines[0].HolderEmails[1] != "r@wso2.com" {
		t.Fatalf("lines = %+v, err = %v", lines, err)
	}
	tm.ExpectQuery(re("WHERE 1 = 1 ORDER BY l.sort_order, l.id")).WillReturnRows(sqlmock.NewRows(cols))
	if lines, err := r.Lines(context.Background(), 0, true); err != nil || lines == nil || len(lines) != 0 {
		t.Fatalf("all years with retired: %+v, %v", lines, err)
	}
}

func TestBudgetSaveAllocationTypeRule_InsertsThenUpdates(t *testing.T) {
	r, tm, _ := newBudgetRepo(t, false)
	code := "SALES_EU"
	in := domain.BudgetAllocationTypeRuleRequest{RuleKind: "LINE", LineCode: &code, UpdatedBy: "fin@example.com"}
	tm.ExpectBegin()
	tm.ExpectQuery(re("FROM budget_allocation_type_rule WHERE allocation_type_id = ? FOR UPDATE")).WithArgs(12).
		WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(0))
	tm.ExpectExec(re("INSERT INTO budget_allocation_type_rule")).
		WithArgs(12, "LINE", "SALES_EU", "fin@example.com").WillReturnResult(sqlmock.NewResult(0, 1))
	tm.ExpectCommit()
	if err := r.SaveAllocationTypeRule(context.Background(), 12, in); err != nil {
		t.Fatal(err)
	}
	tm.ExpectBegin()
	tm.ExpectQuery(re("FROM budget_allocation_type_rule")).WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(1))
	tm.ExpectExec(re("UPDATE budget_allocation_type_rule SET rule_kind = ?, line_code = ?")).
		WithArgs("REGION", nil, "fin@example.com", 12).WillReturnResult(sqlmock.NewResult(0, 1))
	tm.ExpectCommit()
	in.RuleKind, in.LineCode = "REGION", nil
	if err := r.SaveAllocationTypeRule(context.Background(), 12, in); err != nil {
		t.Fatal(err)
	}
}

var budgetTripTestCols = []string{"job", "email", "country", "start", "end", "status", "eng", "type", "cust",
	"year", "line", "rate", "has", "added"}

func TestBudgetTrip_ReadsAndNotFound(t *testing.T) {
	r, tm, _ := newBudgetRepo(t, false)
	tm.ExpectQuery(re("WHERE t.job_number = ?")).WithArgs("TRV-1").WillReturnRows(sqlmock.NewRows(budgetTripTestCols).
		AddRow("TRV-1", "a@wso2.com", "Germany", "2027-01-18", "2027-01-22", "New", "1234", "Pre-Sale", "Acme",
			2027, nil, "2026-12-10", true, "mgr@wso2.com"))
	tm.ExpectQuery(re("FROM travel AS t JOIN travel_agent_employee")).WithArgs("TRV-1").
		WillReturnRows(sqlmock.NewRows([]string{"e"}).AddRow("agent@wso2.com"))
	b, err := r.Trip(context.Background(), "TRV-1")
	if err != nil || b.BudgetLineID != nil || b.BudgetYear == nil || *b.BudgetYear != 2027 || !b.HasRow || b.RateDate != "2026-12-10" || len(b.AgentEmails) != 1 {
		t.Fatalf("trip = %+v, err = %v", b, err)
	}
	tm.ExpectQuery(re("WHERE t.job_number = ?")).WillReturnRows(sqlmock.NewRows(budgetTripTestCols))
	if _, err := r.Trip(context.Background(), "TRV-2"); !errors.Is(err, ErrBudgetNotFound) {
		t.Fatalf("missing trip: %v", err)
	}
}

func TestBudgetLedger_GroupsCostsPerTripSourceCurrency(t *testing.T) {
	r, tm, em := newBudgetRepo(t, true)
	tm.ExpectQuery(re("WHERE DATE(t.start_date) BETWEEN ? AND ? ORDER BY t.start_date, t.job_number LIMIT ?")).
		WithArgs("2027-01-01", "2027-12-31", budgetLedgerTripMax+1).
		WillReturnRows(sqlmock.NewRows([]string{"j", "l", "s", "c", "sd", "ed", "rd"}).
			AddRow("TRV-1", 7, "Cancelled", "Germany", "2027-01-18", "2027-01-22", "2026-12-10").
			AddRow("TRV-2", nil, "New", "India", "2027-02-01", "2027-02-03", "2027-02-01"))
	tm.ExpectQuery(re("FROM invoice AS i")).WithArgs("2027-01-01", "2027-12-31").
		WillReturnRows(sqlmock.NewRows([]string{"j", "c", "a"}).AddRow("TRV-1", "LKR", 412000.0).AddRow("TRV-1", "USD", 10.5))
	tm.ExpectQuery(re("FROM perdiem_payment AS pp")).
		WillReturnRows(sqlmock.NewRows([]string{"j", "c", "a"}).AddRow("TRV-2", "USD", 90.0))
	// Card: one billed in USD reports USD and the billed amount.
	em.ExpectQuery(re("FROM cc_txn AS c")).WithArgs("TRV-1", "TRV-2").
		WillReturnRows(sqlmock.NewRows([]string{"j", "c", "a", "cc", "cca"}).
			AddRow("TRV-1", "EUR", 90.0, "USD", 100.0).AddRow("TRV-1", "EUR", 50.0, "", nil))
	em.ExpectQuery(re("FROM expense_claims AS c")).WithArgs("TRV-1", "TRV-2").
		WillReturnRows(sqlmock.NewRows([]string{"j", "c", "a", "cc", "cca"}).AddRow("TRV-2", "LKR", 1000.0, "", 0.0))
	// Unassigned: blank job number, travel category.
	em.ExpectQuery(re("ec.expense_category LIKE ?")).WithArgs("2027-01-01", "2027-12-31", "%Travel%").
		WillReturnRows(sqlmock.NewRows([]string{"m", "c", "a", "cc", "cca"}).
			AddRow("2027-03", "USD", 800.0, "", nil).AddRow("2027-03", "USD", 12.4, "", nil))
	em.ExpectQuery(re("FROM expense_claims AS c")).WithArgs("2027-01-01", "2027-12-31", "%Travel%").
		WillReturnRows(sqlmock.NewRows([]string{"m", "c", "a", "cc", "cca"}))

	l, err := r.Ledger(context.Background(),
		domain.BudgetLedgerFilter{From: "2027-01-01", To: "2027-12-31", Unassigned: true})
	if err != nil {
		t.Fatal(err)
	}
	if !l.ExpenseAvailable || l.Truncated || len(l.Trips) != 1 || len(l.ClosedTrips) != 1 || l.ClosedTrips[0].BudgetLineID == nil || *l.ClosedTrips[0].BudgetLineID != 7 {
		t.Fatalf("ledger = %+v", l)
	}
	want := []domain.BudgetLedgerCost{
		{JobNumber: "TRV-1", Source: "card", Currency: "EUR", Amount: 50},
		{JobNumber: "TRV-1", Source: "card", Currency: "USD", Amount: 100},
		{JobNumber: "TRV-1", Source: "invoice", Currency: "LKR", Amount: 412000},
		{JobNumber: "TRV-1", Source: "invoice", Currency: "USD", Amount: 10.5},
		{JobNumber: "TRV-2", Source: "claim", Currency: "LKR", Amount: 1000},
		{JobNumber: "TRV-2", Source: "perDiem", Currency: "USD", Amount: 90},
	}
	if len(l.Costs) != len(want) {
		t.Fatalf("costs = %+v", l.Costs)
	}
	for i := range want {
		if l.Costs[i] != want[i] {
			t.Errorf("cost %d = %+v, want %+v", i, l.Costs[i], want[i])
		}
	}
	if l.Unassigned == nil || len(*l.Unassigned) != 1 || (*l.Unassigned)[0] != (domain.BudgetLedgerUnassigned{Source: "card", Month: "2027-03", Currency: "USD", Amount: 812.4}) {
		t.Errorf("unassigned = %+v", l.Unassigned)
	}
}

func TestBudgetLedger_KeysCardCostsByTripJobNumber(t *testing.T) {
	r, tm, em := newBudgetRepo(t, true)
	tm.ExpectQuery(re("FROM travel AS t")).
		WillReturnRows(sqlmock.NewRows([]string{"j", "l", "s", "c", "sd", "ed", "rd"}).
			AddRow("TRV-1", nil, "New", "India", "2027-02-01", "2027-02-03", "2027-02-01"))
	tm.ExpectQuery(re("FROM invoice AS i")).WillReturnRows(sqlmock.NewRows([]string{"j", "c", "a"}))
	tm.ExpectQuery(re("FROM perdiem_payment AS pp")).WillReturnRows(sqlmock.NewRows([]string{"j", "c", "a"}))
	// The expense row spells the job number in lower case; an unknown job is dropped.
	em.ExpectQuery(re("FROM cc_txn AS c")).
		WillReturnRows(sqlmock.NewRows([]string{"j", "c", "a", "cc", "cca"}).
			AddRow("trv-1", "USD", 40.0, "", nil).AddRow("TRV-9", "USD", 5.0, "", nil))
	em.ExpectQuery(re("FROM expense_claims AS c")).WillReturnRows(sqlmock.NewRows([]string{"j", "c", "a", "cc", "cca"}))

	l, err := r.Ledger(context.Background(), domain.BudgetLedgerFilter{From: "2027-01-01", To: "2027-12-31"})
	if err != nil {
		t.Fatal(err)
	}
	if len(l.Costs) != 1 || l.Costs[0] != (domain.BudgetLedgerCost{JobNumber: "TRV-1", Source: "card", Currency: "USD",
		Amount: 40}) {
		t.Fatalf("costs = %+v", l.Costs)
	}
}

func TestBudgetLedger_WithoutExpensePoolHasNoCardClaimOrUnassigned(t *testing.T) {
	r, tm, _ := newBudgetRepo(t, false)
	tm.ExpectQuery(re("FROM travel AS t LEFT JOIN travel_budget")).
		WillReturnRows(sqlmock.NewRows([]string{"j", "l", "s", "c", "sd", "ed", "rd"}).
			AddRow("TRV-1", nil, "New", "Germany", "2027-01-18", "2027-01-22", "2027-01-18"))
	tm.ExpectQuery(re("FROM invoice AS i")).WillReturnRows(sqlmock.NewRows([]string{"j", "c", "a"}).AddRow("TRV-1",
		"USD", 5.0))
	tm.ExpectQuery(re("FROM perdiem_payment AS pp")).WillReturnRows(sqlmock.NewRows([]string{"j", "c", "a"}))
	l, err := r.Ledger(context.Background(), domain.BudgetLedgerFilter{From: "2027-01-01", To: "2027-12-31"})
	if err != nil {
		t.Fatal(err)
	}
	if l.ExpenseAvailable || len(l.Costs) != 1 || l.Costs[0].Source != "invoice" || l.Unassigned != nil {
		t.Errorf("ledger = %+v", l)
	}
}

func TestBudgetLedger_ExpenseFailureDegrades(t *testing.T) {
	r, tm, em := newBudgetRepo(t, true)
	tm.ExpectQuery(re("FROM travel AS t LEFT JOIN travel_budget")).
		WillReturnRows(sqlmock.NewRows([]string{"j", "l", "s", "c", "sd", "ed", "rd"}).
			AddRow("TRV-1", nil, "New", "Germany", "2027-01-18", "2027-01-22", "2027-01-18"))
	tm.ExpectQuery(re("FROM invoice AS i")).WillReturnRows(sqlmock.NewRows([]string{"j", "c", "a"}).AddRow("TRV-1",
		"USD", 5.0))
	tm.ExpectQuery(re("FROM perdiem_payment AS pp")).WillReturnRows(sqlmock.NewRows([]string{"j", "c", "a"}))
	em.ExpectQuery(re("FROM cc_txn AS c")).WillReturnError(errors.New("down"))
	l, err := r.Ledger(context.Background(),
		domain.BudgetLedgerFilter{From: "2027-01-01", To: "2027-12-31", Unassigned: true})
	if err != nil || l.ExpenseAvailable || len(l.Costs) != 1 || l.Unassigned == nil || len(*l.Unassigned) != 0 {
		t.Fatalf("ledger = %+v, err = %v", l, err)
	}
}

// A line that requires approval must keep an owner in the state the transaction leaves, read under the lock.
func TestBudgetUpdateLine_ApprovalKeepsAnOwnerWhateverAConcurrentUpdateDid(t *testing.T) {
	r, tm, _ := newBudgetRepo(t, false)
	for _, c := range []struct {
		required bool
		owners   int
		wantErr  bool
	}{{true, 0, true}, {true, 1, false}, {false, 0, false}} {
		tm.ExpectBegin()
		tm.ExpectExec(re("UPDATE budget_line SET function_name = ?")).WillReturnResult(sqlmock.NewResult(0, 1))
		tm.ExpectQuery(re("SELECT approval_required FROM budget_line WHERE id = ? FOR UPDATE")).WithArgs(7).
			WillReturnRows(sqlmock.NewRows([]string{"a"}).AddRow(c.required))
		tm.ExpectQuery(re("SELECT COUNT(*) FROM budget_line_holder WHERE line_id = ? FOR UPDATE")).WithArgs(7).
			WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(c.owners))
		if c.wantErr {
			tm.ExpectRollback()
		} else {
			tm.ExpectCommit()
		}
		err := r.UpdateLine(context.Background(), 7,
			domain.BudgetLineUpdateRequest{FunctionName: "Sales", SubFunction: "EU", AmountUSD: 1, Status: "Active"})
		if (err != nil) != c.wantErr {
			t.Errorf("required=%v owners=%d: err = %v", c.required, c.owners, err)
		}
	}
	if err := tm.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// A leftover REGION, TEAM or ENGAGEMENT rule reads as no line in the list, like everywhere else.
func TestBudgetAllocationTypeRules_LegacyKindsReadAsNone(t *testing.T) {
	r, tm, _ := newBudgetRepo(t, false)
	tm.ExpectQuery(re("FROM budget_allocation_type_rule ORDER BY allocation_type_id")).
		WillReturnRows(sqlmock.NewRows([]string{"a", "k", "c"}).AddRow(1, "LINE", "SALES").AddRow(2, "REGION", "X").
			AddRow(3, "TEAM", nil).AddRow(4, "NONE", nil))
	got, err := r.AllocationTypeRules(context.Background())
	if err != nil || len(got) != 4 || got[0].RuleKind != "LINE" || *got[0].LineCode != "SALES" {
		t.Fatalf("got %+v err %v", got, err)
	}
	for _, x := range got[1:] {
		if x.RuleKind != "NONE" || x.LineCode != nil {
			t.Errorf("type %d: %+v, want NONE without a line", x.AllocationTypeID, x)
		}
	}
}

// A line with requests waiting for a decision cannot be retired (by either way), and says how many wait.
func TestBudgetRetireLine_RefusedWhileRequestsWait(t *testing.T) {
	withAllocationBudget(t, true)
	r, tm, _ := newBudgetRepo(t, false)
	open := func(n int) {
		tm.ExpectBegin()
		tm.ExpectQuery(re("SELECT id FROM budget_line WHERE id = ? FOR UPDATE")).WithArgs(7).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(7))
		tm.ExpectQuery(re("FROM allocation_budget WHERE budget_line_id = ? AND status IN (?, ?)")).
			WithArgs(7, "Pending", "PendingLeadership").WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(n))
	}
	open(3)
	tm.ExpectRollback()
	err := r.RetireLine(context.Background(), 7, "fin@example.com")
	var c *apierror.ConflictError
	if !errors.As(err, &c) || !strings.Contains(c.Msg, "3 request(s)") {
		t.Fatalf("retire = %v, want a 409 naming 3 requests", err)
	}
	open(2)
	tm.ExpectRollback()
	err = r.UpdateLine(context.Background(), 7, domain.BudgetLineUpdateRequest{FunctionName: "Sales", Status: "Retired"})
	if !errors.As(err, &c) {
		t.Fatalf("update to Retired = %v, want a 409", err)
	}
	open(0)
	tm.ExpectExec(re("UPDATE budget_line SET status = ?")).WillReturnResult(sqlmock.NewResult(0, 1))
	tm.ExpectCommit()
	if err := r.RetireLine(context.Background(), 7, "fin@example.com"); err != nil {
		t.Fatalf("no waiting request: %v", err)
	}
	if err := tm.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// The line is read with a shared lock inside the transaction that writes a request, so it serialises with a
// retirement (which locks the line first and then counts): sqlmock fixes the statements and their order.
func TestLineApproval_TakesASharedLockOnTheLine(t *testing.T) {
	db, mock := mockDB(t)
	mock.ExpectBegin()
	mock.ExpectQuery(re("FROM budget_line AS l WHERE l.id = ? AND l.status = 'Active' AND (? IS NULL OR l.budget_year = ?) LOCK IN SHARE MODE")).
		WithArgs(7, 2027, 2027).WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(1))
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	year := 2027
	if needs, err := lineApproval(context.Background(), tx, 7, &year); err != nil || !needs {
		t.Fatalf("needs = %v err = %v", needs, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// The first line created in an empty year may have the code of a line the rollover has just copied from the previous
// year: the admin's values go onto that row, with no conflict, and the rest of the year stays copied.
func TestBudgetCreateLine_ACodeJustCopiedByTheRolloverTakesTheAdminsValues(t *testing.T) {
	r, tm, _ := newBudgetRepo(t, false)
	yes := true
	in := domain.BudgetLineCreateRequest{Year: 2027, Code: "X", FunctionName: "Sales", SubFunction: "NA", AmountUSD: 10,
		SortOrder: 5, CreatedBy: "fin@example.com", ApprovalRequired: &yes, HolderEmails: &[]string{"a@wso2.com"}}
	tm.ExpectBegin()
	tm.ExpectQuery(re("SELECT COUNT(*) FROM budget_line WHERE budget_year = ?")).WithArgs(2027).
		WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(0))
	tm.ExpectQuery(re("SELECT MAX(budget_year) FROM budget_line WHERE budget_year < ?")).
		WillReturnRows(sqlmock.NewRows([]string{"y"}).AddRow(2026))
	tm.ExpectExec(re("INSERT IGNORE INTO budget_line (")).WillReturnResult(sqlmock.NewResult(0, 3))
	tm.ExpectExec(re("INSERT IGNORE INTO budget_line_holder")).WillReturnResult(sqlmock.NewResult(0, 2))
	tm.ExpectQuery(re("SELECT id FROM budget_line WHERE budget_year = ? AND code = ?")).WithArgs(2027, "X").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(7))
	tm.ExpectExec(re("UPDATE budget_line SET function_name = ?, sub_function = ?, amount_usd = ?")).
		WithArgs("Sales", "NA", 10.0, "Active", 5, true, "fin@example.com", int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
	tm.ExpectExec(re("DELETE FROM budget_line_holder WHERE line_id = ?")).WithArgs(int64(7)).WillReturnResult(sqlmock.NewResult(0, 2))
	tm.ExpectExec(re("INSERT INTO budget_line_holder (line_id, email)")).WithArgs(int64(7), "a@wso2.com").
		WillReturnResult(sqlmock.NewResult(0, 1))
	tm.ExpectCommit()
	if id, err := r.CreateLine(context.Background(), in); err != nil || id != 7 {
		t.Fatalf("id = %d, err = %v", id, err)
	}
	if err := tm.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
