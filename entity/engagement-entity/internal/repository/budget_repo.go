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
	"database/sql"
	"errors"
	"fmt"
	"log"
	"math"
	"sort"
	"strings"

	"github.com/go-sql-driver/mysql"

	"github.com/wso2-open-operations/finance-tools/entity/engagement-entity/internal/apierror"
	"github.com/wso2-open-operations/finance-tools/entity/engagement-entity/internal/audit"
	"github.com/wso2-open-operations/finance-tools/entity/engagement-entity/internal/domain"
)

// ErrBudgetNotFound is returned when a budget line or trip does not exist.
var ErrBudgetNotFound = errors.New("budget record not found")

// budgetLedgerTripMax caps the trips of one ledger call.
const budgetLedgerTripMax = domain.DashboardCostLinesMax

// BudgetRepository reads and writes the travel budget tables of travelapp,
// and reads trip costs of travelapp and expense_app. Every write records its
// audit_event rows.
type BudgetRepository interface {
	Years(ctx context.Context) ([]domain.BudgetYear, error)
	// Lines lists the lines of year (0: every year), ordered by sort_order, id.
	Lines(ctx context.Context, year int, includeRetired bool) ([]domain.BudgetLine, error)
	Line(ctx context.Context, id int) (domain.BudgetLine, error)
	LineCodeExists(ctx context.Context, code string) (bool, error)
	CreateLine(ctx context.Context, in domain.BudgetLineCreateRequest) (int, error)
	UpdateLine(ctx context.Context, id int, in domain.BudgetLineUpdateRequest) error
	RetireLine(ctx context.Context, id int, actor string) error

	AllocationTypeRules(ctx context.Context) ([]domain.BudgetAllocationTypeRule, error)
	SaveAllocationTypeRule(ctx context.Context, id int, in domain.BudgetAllocationTypeRuleRequest) error

	// Trip returns ErrBudgetNotFound when the trip does not exist.
	Trip(ctx context.Context, jobNumber string) (domain.BudgetTrip, error)
	Ledger(ctx context.Context, f domain.BudgetLedgerFilter) (domain.BudgetLedger, error)
}

// budgetRepo is the SQL of the travel budget lines, years, rules, the trip view and the cost ledger.
type budgetRepo struct{ travel, expense *sql.DB }

// NewBudgetRepository constructs a BudgetRepository. travel is the travelapp
// pool; expense is the expense_app pool (read-only), nil when not configured.
func NewBudgetRepository(travel, expense *sql.DB) BudgetRepository {
	return &budgetRepo{travel: travel, expense: expense}
}

// budgetNullable is nil for a nil string, else its value, for a nullable column.
func budgetNullable(s *string) any {
	if s == nil {
		return nil
	}
	return *s
}

// budgetRound rounds a USD amount to cents.
func budgetRound(v float64) float64 { return math.Round(v*100) / 100 }

// budgetIsDuplicate reports whether err is MySQL's duplicate key error.
func budgetIsDuplicate(err error) bool {
	var me *mysql.MySQLError
	return errors.As(err, &me) && me.Number == 1062
}

// Years lists the budget years, ascending: the years that have lines, then the years up to the current UTC year plus
// BudgetYearMaxAhead that would be rolled over from them when needed (nothing is created here).
func (r *budgetRepo) Years(ctx context.Context) ([]domain.BudgetYear, error) {
	rows, err := r.travel.QueryContext(ctx, `SELECT DISTINCT budget_year FROM budget_line ORDER BY budget_year`)
	if err != nil {
		return nil, fmt.Errorf("budget.Years: %w", err)
	}
	defer rows.Close()
	out := []domain.BudgetYear{}
	add := func(y int) {
		out = append(out, domain.BudgetYear{Year: y, StartDate: fmt.Sprintf("%d-01-01", y), EndDate: fmt.Sprintf("%d-12-31", y),
			IsActive: true})
	}
	for rows.Next() {
		var y int
		if err := rows.Scan(&y); err != nil {
			return nil, fmt.Errorf("budget.Years scan: %w", err)
		}
		add(y)
	}
	if err := rows.Err(); err != nil || len(out) == 0 {
		return out, err
	}
	for y := out[len(out)-1].Year + 1; y <= budgetNow().UTC().Year()+BudgetYearMaxAhead; y++ {
		add(y)
	}
	return out, nil
}

// budgetLineCols reads approval_required only once v1.2.2 has run.
func budgetLineCols() string {
	approval := "0"
	if HasBudgetApproval() {
		approval = "l.approval_required"
	}
	return `l.id, l.budget_year, l.code, l.function_name, l.sub_function,
	l.amount_usd, l.status, l.sort_order, l.updated_by, DATE_FORMAT(l.updated_at, '%Y-%m-%dT%H:%i:%s'), ` + approval
}

// scanBudgetLine reads one budget_line row (budgetLineCols).
func scanBudgetLine(sc interface{ Scan(...any) error }) (domain.BudgetLine, error) {
	var (
		l            domain.BudgetLine
		updBy, updAt sql.NullString
	)
	if err := sc.Scan(&l.ID, &l.Year, &l.Code, &l.FunctionName, &l.SubFunction,
		&l.AmountUSD, &l.Status, &l.SortOrder, &updBy, &updAt, &l.ApprovalRequired); err != nil {
		return l, err
	}
	l.HolderEmails = []string{}
	l.UpdatedBy, l.UpdatedAt = nullStr(updBy), nullStr(updAt)
	return l, nil
}

// fillHolders sets HolderEmails (sorted) of each line from budget_line_holder.
func (r *budgetRepo) fillHolders(ctx context.Context, lines []domain.BudgetLine) error {
	if len(lines) == 0 {
		return nil
	}
	at := make(map[int]int, len(lines))
	ids := make([]int, len(lines))
	for i, l := range lines {
		at[l.ID], ids[i] = i, l.ID
	}
	rows, err := r.travel.QueryContext(ctx, `SELECT line_id, email FROM budget_line_holder
		WHERE line_id IN (`+Placeholders(len(ids))+`) ORDER BY line_id, email`, Args(ids)...)
	if err != nil {
		return fmt.Errorf("budget.fillHolders: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			id    int
			email string
		)
		if err := rows.Scan(&id, &email); err != nil {
			return fmt.Errorf("budget.fillHolders scan: %w", err)
		}
		if i, ok := at[id]; ok {
			lines[i].HolderEmails = append(lines[i].HolderEmails, email)
		}
	}
	// A line never requires approval without an owner.
	for i := range lines {
		lines[i].ApprovalRequired = lines[i].ApprovalRequired && len(lines[i].HolderEmails) > 0
	}
	return rows.Err()
}

// replaceHolders makes emails the holders of line id, in tx.
func replaceHolders(ctx context.Context, tx *sql.Tx, id int64, emails []string) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM budget_line_holder WHERE line_id = ?`, id); err != nil {
		return fmt.Errorf("budget.replaceHolders delete: %w", err)
	}
	for _, e := range emails {
		if _, err := tx.ExecContext(ctx, `INSERT INTO budget_line_holder (line_id, email) VALUES (?, ?)`, id, e); err != nil {
			return fmt.Errorf("budget.replaceHolders insert: %w", err)
		}
	}
	return nil
}

// Lines lists the lines of a year with their holders, retired ones only when asked.
func (r *budgetRepo) Lines(ctx context.Context, year int, includeRetired bool) ([]domain.BudgetLine, error) {
	q := `SELECT ` + budgetLineCols() + ` FROM budget_line AS l WHERE 1 = 1`
	var args []any
	if year > 0 {
		// A year that has no lines yet is rolled over first, so every reader sees the same lines (a read that writes).
		if err := rollOverYearIn(ctx, r.travel, year); err != nil {
			return nil, err
		}
		q += ` AND l.budget_year = ?`
		args = append(args, year)
	}
	if !includeRetired {
		q += ` AND l.status = ?`
		args = append(args, domain.BudgetLineActive)
	}
	rows, err := r.travel.QueryContext(ctx, q+` ORDER BY l.sort_order, l.id`, args...)
	if err != nil {
		return nil, fmt.Errorf("budget.Lines: %w", err)
	}
	defer rows.Close()
	out := []domain.BudgetLine{}
	for rows.Next() {
		l, err := scanBudgetLine(rows)
		if err != nil {
			return nil, fmt.Errorf("budget.Lines scan: %w", err)
		}
		out = append(out, l)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	if err := r.fillHolders(ctx, out); err != nil {
		return nil, err
	}
	return out, nil
}

// Line returns one line with its holders.
func (r *budgetRepo) Line(ctx context.Context, id int) (domain.BudgetLine, error) {
	l, err := scanBudgetLine(r.travel.QueryRowContext(ctx, `SELECT `+budgetLineCols()+` FROM budget_line AS l WHERE l.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return l, ErrBudgetNotFound
	}
	if err != nil {
		return l, fmt.Errorf("budget.Line: %w", err)
	}
	one := []domain.BudgetLine{l}
	if err := r.fillHolders(ctx, one); err != nil {
		return l, err
	}
	return one[0], nil
}

// LineCodeExists reports whether a line with that code exists in any year.
func (r *budgetRepo) LineCodeExists(ctx context.Context, code string) (bool, error) {
	var n int
	if err := r.travel.QueryRowContext(ctx, `SELECT COUNT(*) FROM budget_line WHERE code = ?`, code).Scan(&n); err != nil {
		return false, fmt.Errorf("budget.LineCodeExists: %w", err)
	}
	return n > 0, nil
}

// budgetAudit is the audit event of a budget table write.
func budgetAudit(action audit.Action, entity, actor string) audit.Event {
	return audit.Event{Action: action, EntityType: entity, Actor: actor}
}

// CreateLine inserts an Active line; a duplicate (year, code) is a conflict.
func (r *budgetRepo) CreateLine(ctx context.Context, in domain.BudgetLineCreateRequest) (int, error) {
	var id int64
	err := WithTx(ctx, r.travel, func(tx *sql.Tx) error {
		if err := rollOverYear(ctx, tx, in.Year); err != nil { // a new line never leaves its year half copied
			return err
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO budget_line (budget_year, code, function_name, sub_function,
				amount_usd, status, sort_order, created_by)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			in.Year, in.Code, in.FunctionName, in.SubFunction,
			in.AmountUSD, domain.BudgetLineActive, in.SortOrder, nullableActor(in.CreatedBy))
		if err == nil && in.ApprovalRequired != nil && *in.ApprovalRequired && HasBudgetApproval() {
			var id int64
			if id, err = res.LastInsertId(); err == nil {
				_, err = tx.ExecContext(ctx, `UPDATE budget_line SET approval_required = 1 WHERE id = ?`, id)
			}
		}
		if err != nil {
			if budgetIsDuplicate(err) {
				return &apierror.ConflictError{Msg: "A budget line with this code already exists for the year."}
			}
			return fmt.Errorf("budget.CreateLine: %w", err)
		}
		if id, err = res.LastInsertId(); err != nil {
			return fmt.Errorf("budget.CreateLine id: %w", err)
		}
		if in.HolderEmails != nil {
			if err := replaceHolders(ctx, tx, id, *in.HolderEmails); err != nil {
				return err
			}
		}
		return audit.Inserted("budget_line", "id", id).Record(ctx, tx, budgetAudit(audit.Create, "budget_line", in.CreatedBy))
	})
	return int(id), err
}

// nullableActor is nil for an empty actor, else the actor, for a nullable column.
func nullableActor(s string) any {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return s
}

// UpdateLine saves a line's amount, status, holders and approval switch.
func (r *budgetRepo) UpdateLine(ctx context.Context, id int, in domain.BudgetLineUpdateRequest) error {
	return WithTx(ctx, r.travel, func(tx *sql.Tx) error {
		if in.Status == domain.BudgetLineRetired {
			if err := noOpenRequestsOnLine(ctx, tx, id); err != nil {
				return err
			}
		}
		t, err := audit.Track(ctx, tx, "budget_line", "id", `id = ?`, id)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE budget_line SET function_name = ?, sub_function = ?,
				amount_usd = ?, sort_order = ?, status = ?, updated_by = ?, updated_at = NOW()
			WHERE id = ?`,
			in.FunctionName, in.SubFunction,
			in.AmountUSD, in.SortOrder, in.Status, nullableActor(in.UpdatedBy), id); err != nil {
			return fmt.Errorf("budget.UpdateLine: %w", err)
		}
		if in.ApprovalRequired != nil && HasBudgetApproval() {
			if _, err := tx.ExecContext(ctx, `UPDATE budget_line SET approval_required = ? WHERE id = ?`, *in.ApprovalRequired, id); err != nil {
				return fmt.Errorf("budget.UpdateLine approval: %w", err)
			}
		}
		if in.HolderEmails != nil {
			if err := replaceHolders(ctx, tx, int64(id), *in.HolderEmails); err != nil {
				return err
			}
		}
		if HasBudgetApproval() {
			// The row is locked by the UPDATE above, so what is read here (locking reads, the latest committed
			// state) is what this transaction leaves: a line that requires approval keeps an owner, whatever
			// a concurrent update did. Clearing the last owner while turning approval off passes.
			var required bool
			var owners int
			if err := tx.QueryRowContext(ctx, `SELECT approval_required FROM budget_line WHERE id = ? FOR UPDATE`, id).Scan(&required); err != nil {
				return fmt.Errorf("budget.UpdateLine approval read: %w", err)
			}
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM budget_line_holder WHERE line_id = ? FOR UPDATE`, id).Scan(&owners); err != nil {
				return fmt.Errorf("budget.UpdateLine owners read: %w", err)
			}
			if required && owners == 0 {
				return &apierror.ValidationError{Msg: BudgetApprovalNeedsOwner}
			}
		}
		return t.Record(ctx, tx, budgetAudit(audit.Update, "budget_line", in.UpdatedBy))
	})
}

// BudgetApprovalNeedsOwner is the one rule of approval_required: a line that requires approval keeps an owner.
const BudgetApprovalNeedsOwner = "Add an owner before turning approval on, or turn approval off."

// noOpenRequestsOnLine refuses (409) to retire a line while allocations wait for a decision on it: their approval
// would be blocked on a line that is no longer Active. They must be decided first.
//
// It must be the first statement of the transaction: the line row is locked (FOR UPDATE) before the count, and the
// count is the transaction's first consistent read, so it sees every request committed by a writer that held the
// line (lineApproval takes it shared, inside the transaction that writes the request, after that request's
// allocation_budget row). Lock order is therefore allocation_budget row, then budget_line, and this path locks only
// the line, so it cannot deadlock with Decide, ChangeLine or ensure; a writer that comes after waits for the retirement
// and then finds the line Retired (a 400).
func noOpenRequestsOnLine(ctx context.Context, tx *sql.Tx, id int) error {
	if !HasAllocationBudget() {
		return nil
	}
	var locked int
	if err := tx.QueryRowContext(ctx, `SELECT id FROM budget_line WHERE id = ? FOR UPDATE`, id).Scan(&locked); err != nil &&
		!errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("budget.retire lock line: %w", err)
	}
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM allocation_budget WHERE budget_line_id = ? AND status IN (?, ?)`,
		id, domain.AllocationBudgetPending, domain.AllocationBudgetPendingLeadership).Scan(&n); err != nil {
		return fmt.Errorf("budget.retire open requests: %w", err)
	}
	if n > 0 {
		return conflict(fmt.Sprintf("This line cannot be retired: %d request(s) are waiting for a decision on it. Decide them first.", n))
	}
	return nil
}

// RetireLine is the soft delete: status Retired. Trips keep the line.
func (r *budgetRepo) RetireLine(ctx context.Context, id int, actor string) error {
	return WithTx(ctx, r.travel, func(tx *sql.Tx) error {
		if err := noOpenRequestsOnLine(ctx, tx, id); err != nil {
			return err
		}
		t, err := audit.Track(ctx, tx, "budget_line", "id", `id = ?`, id)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE budget_line SET status = ?, updated_by = ?, updated_at = NOW()
			WHERE id = ?`, domain.BudgetLineRetired, nullableActor(actor), id); err != nil {
			return fmt.Errorf("budget.RetireLine: %w", err)
		}
		return t.Record(ctx, tx, budgetAudit(audit.Update, "budget_line", actor))
	})
}

// AllocationTypeRules lists the allocation type to line rules.
func (r *budgetRepo) AllocationTypeRules(ctx context.Context) ([]domain.BudgetAllocationTypeRule, error) {
	rows, err := r.travel.QueryContext(ctx, `SELECT allocation_type_id, rule_kind, line_code
		FROM budget_allocation_type_rule ORDER BY allocation_type_id`)
	if err != nil {
		return nil, fmt.Errorf("budget.AllocationTypeRules: %w", err)
	}
	defer rows.Close()
	out := []domain.BudgetAllocationTypeRule{}
	for rows.Next() {
		var (
			ru   domain.BudgetAllocationTypeRule
			code sql.NullString
		)
		if err := rows.Scan(&ru.AllocationTypeID, &ru.RuleKind, &code); err != nil {
			return nil, fmt.Errorf("budget.AllocationTypeRules scan: %w", err)
		}
		ru.LineCode = nullStr(code)
		if ru.RuleKind != domain.BudgetRuleLine {
			// A leftover REGION, TEAM or ENGAGEMENT row reads as no line.
			ru.RuleKind, ru.LineCode = domain.BudgetRuleNone, nil
		}
		out = append(out, ru)
	}
	return out, rows.Err()
}

// upsert runs update (with its audit tracker) when the row exists, else
// insert, in tx. exists counts the row with a lock.
func budgetUpsert(ctx context.Context, tx *sql.Tx, table, key string, keyVal any, actor string,
	insert func() error, update func() error) error {
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+table+` WHERE `+key+` = ? FOR UPDATE`, keyVal).Scan(&n); err != nil {
		return fmt.Errorf("budget.%s exists: %w", table, err)
	}
	if n == 0 {
		if err := insert(); err != nil {
			return err
		}
		return audit.Inserted(table, key, keyVal).Record(ctx, tx, budgetAudit(audit.Create, table, actor))
	}
	t, err := audit.Track(ctx, tx, table, key, key+` = ?`, keyVal)
	if err != nil {
		return err
	}
	if err := update(); err != nil {
		return err
	}
	return t.Record(ctx, tx, budgetAudit(audit.Update, table, actor))
}

// SaveAllocationTypeRule sets the rule of one allocation type, inserting or updating it.
func (r *budgetRepo) SaveAllocationTypeRule(ctx context.Context, id int,
	in domain.BudgetAllocationTypeRuleRequest) error {
	return WithTx(ctx, r.travel, func(tx *sql.Tx) error {
		return budgetUpsert(ctx, tx, "budget_allocation_type_rule", "allocation_type_id", id, in.UpdatedBy,
			func() error {
				_, err := tx.ExecContext(ctx, `INSERT INTO budget_allocation_type_rule
						(allocation_type_id, rule_kind, line_code, updated_by, updated_at) VALUES (?, ?, ?, ?, NOW())`,
					id, in.RuleKind, budgetNullable(in.LineCode), nullableActor(in.UpdatedBy))
				return wrapBudget("budget.SaveAllocationTypeRule", err)
			},
			func() error {
				_, err := tx.ExecContext(ctx, `UPDATE budget_allocation_type_rule SET rule_kind = ?, line_code = ?,
						updated_by = ?, updated_at = NOW() WHERE allocation_type_id = ?`,
					in.RuleKind, budgetNullable(in.LineCode), nullableActor(in.UpdatedBy), id)
				return wrapBudget("budget.SaveAllocationTypeRule", err)
			})
	})
}

// wrapBudget wraps a failed budget write with what was being written.
func wrapBudget(what string, err error) error {
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}

// budgetTripCols reads the approval fields only once v1.2.2 has run.
func budgetTripCols() string {
	approval := `NULL, NULL, NULL, NULL`
	if HasBudgetApproval() {
		approval = `tb.approval_status, tb.approval_reason, tb.approval_decided_by,
	DATE_FORMAT(tb.approval_decided_at, '%Y-%m-%dT%H:%i:%s')`
	}
	return budgetTripBaseCols + `, t.added_by, ` + approval
}

const budgetTripBaseCols = `t.job_number, t.traveller_email, ` + dashboardTripCountry + `,
	DATE_FORMAT(t.start_date, '%Y-%m-%d'), DATE_FORMAT(t.end_date, '%Y-%m-%d'), t.status, t.engagement_id,
	t.engagement_type, t.customer_name,
	COALESCE(tb.budget_year, (SELECT l.budget_year FROM budget_line AS l WHERE l.budget_year = YEAR(t.start_date) LIMIT 1)),
	tb.budget_line_id,
	DATE_FORMAT(COALESCE(tb.rate_date, DATE(t.start_date)), '%Y-%m-%d'), tb.job_number IS NOT NULL`

const budgetTripFrom = ` FROM travel AS t LEFT JOIN travel_budget AS tb ON tb.job_number = t.job_number`

// scanBudgetTrip reads one trip row with its budget columns.
func scanBudgetTrip(sc interface{ Scan(...any) error }) (domain.BudgetTrip, error) {
	var (
		b                                          domain.BudgetTrip
		email, country, status, eng, engType, cust sql.NullString
		addedBy, apStatus, apReason, apBy, apAt    sql.NullString
		year, line                                 sql.NullInt64
	)
	if err := sc.Scan(&b.JobNumber, &email, &country, &b.StartDate, &b.EndDate, &status, &eng, &engType, &cust,
		&year, &line, &b.RateDate, &b.HasRow, &addedBy, &apStatus, &apReason, &apBy, &apAt); err != nil {
		return b, err
	}
	b.AddedBy, b.ApprovalStatus, b.ApprovalReason = nullStr(addedBy), nullStr(apStatus), nullStr(apReason)
	b.ApprovalDecidedBy, b.ApprovalDecidedAt = nullStr(apBy), nullStr(apAt)
	b.TravellerEmail, b.Country, b.Status, b.EngagementID = nullStr(email), nullStr(country), nullStr(status), nullStr(eng)
	b.EngagementType, b.CustomerName = nullStr(engType), nullStr(cust)
	b.BudgetYear, b.BudgetLineID = nullInt(year), nullInt(line)
	return b, nil
}

// nullInt is nil for a NULL integer, else a pointer to it.
func nullInt(n sql.NullInt64) *int {
	if !n.Valid {
		return nil
	}
	v := int(n.Int64)
	return &v
}

// Trip returns a trip with its budget row, ErrBudgetNotFound when there is no such trip.
func (r *budgetRepo) Trip(ctx context.Context, jobNumber string) (domain.BudgetTrip, error) {
	b, err := scanBudgetTrip(r.travel.QueryRowContext(ctx, `SELECT `+budgetTripCols()+budgetTripFrom+` WHERE t.job_number = ?`, jobNumber))
	if errors.Is(err, sql.ErrNoRows) {
		return b, ErrBudgetNotFound
	}
	if err != nil {
		return b, fmt.Errorf("budget.Trip: %w", err)
	}
	return b, r.fillAgentEmails(ctx, &b)
}

// fillAgentEmails sets AgentEmails: the active employees of the trip's agency.
func (r *budgetRepo) fillAgentEmails(ctx context.Context, b *domain.BudgetTrip) error {
	b.AgentEmails = []string{}
	rows, err := r.travel.QueryContext(ctx, `SELECT tae.wso2_email FROM travel AS t
		JOIN travel_agent_employee AS tae ON tae.travel_agent_id = t.travel_agent_id AND tae.status = 'Active'
		WHERE t.job_number = ? ORDER BY tae.wso2_email`, b.JobNumber)
	if err != nil {
		return fmt.Errorf("budget.Trip agents: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var e string
		if err := rows.Scan(&e); err != nil {
			return fmt.Errorf("budget.Trip agents scan: %w", err)
		}
		b.AgentEmails = append(b.AgentEmails, e)
	}
	return rows.Err()
}

// intPtr is nil for a nil pointer, else its value, for a nullable column argument.
func intPtr(p *int) any {
	if p == nil {
		return nil
	}
	return *p
}

// BudgetStatesWhere is a condition on the travel table aliased t that keeps the
// trips in any of the budget states, "" when none is valid. Without the budget
// tables nothing has a line, and without the approval columns nothing needs
// approval.
func BudgetStatesWhere(states []string) string {
	has := func(cond string) string {
		return `EXISTS (SELECT 1 FROM travel_budget AS b WHERE b.job_number = t.job_number AND ` + cond + `)`
	}
	approval := func(status string) string {
		if !HasBudgetApproval() {
			return `1 = 0`
		}
		return has(`b.budget_line_id IS NOT NULL AND b.approval_status = '` + status + `'`)
	}
	var conds []string
	for _, st := range states {
		switch st {
		case domain.BudgetStateNotSet:
			if HasBudgetTables() {
				conds = append(conds, `NOT `+has(`b.budget_line_id IS NOT NULL`))
			} else {
				conds = append(conds, `1 = 1`)
			}
		case domain.BudgetStatePending:
			conds = append(conds, approval(domain.BudgetApprovalPending))
		case domain.BudgetStateApproved:
			conds = append(conds, approval(domain.BudgetApprovalApproved))
		case domain.BudgetStateRejected:
			conds = append(conds, approval(domain.BudgetApprovalRejected))
		case domain.BudgetStateNoApproval:
			switch {
			case !HasBudgetTables():
				conds = append(conds, `1 = 0`)
			case HasBudgetApproval():
				conds = append(conds, has(`b.budget_line_id IS NOT NULL AND b.approval_status IS NULL`))
			default:
				conds = append(conds, has(`b.budget_line_id IS NOT NULL`))
			}
		}
	}
	if len(conds) == 0 {
		return ""
	}
	return `(` + strings.Join(conds, ` OR `) + `)`
}

// budgetCostKey groups ledger costs by job, source and currency.
type budgetCostKey struct{ job, source, currency string }

// What counts as spent: processed costs only. A travel invoice is Complete
// (pushed to NetSuite), a per diem payment has ns_status Complete, a card
// transaction is submitted (to NetSuite after Finance approval), an expense
// claim has status 3 (approved by Finance; -1 deleted, 0 pending approval,
// 1 rejected, 2 lead approved). Cancelled and On Hold trips count nothing.
const (
	budgetInvoiceProcessedSQL = `COALESCE(i.status, '') = 'Complete'`
	budgetPerDiemProcessedSQL = `COALESCE(pp.ns_status, '') = 'Complete'`
	budgetCardProcessedSQL    = `COALESCE(c.status, '') = 'submitted'`
	budgetClaimProcessedSQL   = `COALESCE(c.status, '') = '3'`
	budgetTripCountsSQL       = `COALESCE(t.status, '') NOT IN ('Cancelled', 'On Hold')`
)

// Ledger lists the trips starting in f's range with their summed costs per
// source and currency (cancelled trips included). Card and claim costs and
// the unassigned travel spend come from expense_app; without that pool, or
// when it fails, ExpenseAvailable is false and they are left out.
func (r *budgetRepo) Ledger(ctx context.Context, f domain.BudgetLedgerFilter) (domain.BudgetLedger, error) {
	out := domain.BudgetLedger{From: f.From, To: f.To, Trips: []domain.BudgetLedgerTrip{},
		Costs:    []domain.BudgetLedgerCost{},
		Awaiting: []domain.BudgetLedgerAwaiting{}}
	rows, err := r.travel.QueryContext(ctx, `SELECT t.job_number, tb.budget_line_id, t.status, `+dashboardTripCountry+`,
			DATE_FORMAT(t.start_date, '%Y-%m-%d'), DATE_FORMAT(t.end_date, '%Y-%m-%d'),
			DATE_FORMAT(COALESCE(tb.rate_date, DATE(t.start_date)), '%Y-%m-%d'), `+budgetApprovalCol()+budgetTripFrom+`
		WHERE DATE(t.start_date) BETWEEN ? AND ? AND `+budgetTripCountsSQL+` ORDER BY t.start_date, t.job_number LIMIT ?`,
		f.From, f.To, budgetLedgerTripMax+1)
	if err != nil {
		return out, fmt.Errorf("budget.Ledger trips: %w", err)
	}
	var jobs []string
	for rows.Next() {
		var (
			tr              domain.BudgetLedgerTrip
			line            sql.NullInt64
			status, country sql.NullString
		)
		var approval sql.NullString
		if err := rows.Scan(&tr.JobNumber, &line, &status, &country, &tr.StartDate, &tr.EndDate, &tr.RateDate,
			&approval); err != nil {
			rows.Close()
			return out, fmt.Errorf("budget.Ledger trips scan: %w", err)
		}
		tr.BudgetLineID, tr.Status, tr.Country, tr.ApprovalStatus = nullInt(line), nullStr(status), nullStr(country), nullStr(approval)
		out.Trips = append(out.Trips, tr)
		jobs = append(jobs, tr.JobNumber)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return out, fmt.Errorf("budget.Ledger trips rows: %w", err)
	}
	if len(out.Trips) > budgetLedgerTripMax {
		out.Truncated = true
		out.Trips, jobs = out.Trips[:budgetLedgerTripMax], jobs[:budgetLedgerTripMax]
	}

	if out.Awaiting, out.AwaitingTruncated, err = r.awaiting(ctx, f); err != nil {
		return out, err
	}
	sums := map[budgetCostKey]float64{}
	if err := r.travelCosts(ctx, f, sums); err != nil {
		return out, err
	}
	var unassigned []domain.BudgetLedgerUnassigned
	if r.expense != nil {
		if unassigned, err = r.expenseCosts(ctx, f, jobs, sums); err != nil {
			// Card and claim spend is an add-on: the ledger still serves
			// invoices and per diems.
			log.Printf("budget.Ledger: expense_app unavailable: %v", err)
			for k := range sums {
				if k.source == domain.DashboardCostCard || k.source == domain.DashboardCostClaim {
					delete(sums, k)
				}
			}
			unassigned = nil
		} else {
			out.ExpenseAvailable = true
		}
	}
	keys := make([]budgetCostKey, 0, len(sums))
	for k := range sums {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := keys[i], keys[j]
		if a.job != b.job {
			return a.job < b.job
		}
		if a.source != b.source {
			return a.source < b.source
		}
		return a.currency < b.currency
	})
	for _, k := range keys {
		out.Costs = append(out.Costs,
			domain.BudgetLedgerCost{JobNumber: k.job, Source: k.source, Currency: k.currency, Amount: budgetRound(sums[k])})
	}
	if f.Unassigned {
		if unassigned == nil {
			unassigned = []domain.BudgetLedgerUnassigned{}
		}
		out.Unassigned = &unassigned
	}
	return out, nil
}

// budgetApprovalCol is the trip's v1 approval status, NULL before v1.2.2.
func budgetApprovalCol() string {
	if HasBudgetApproval() {
		return `tb.approval_status`
	}
	return `NULL`
}

// awaiting lists what still waits for a budget approval and starts in range:
// allocations Pending (owner) or PendingLeadership, and pre-existing trips
// Pending on a v1 row. Their costs are not in the ledger's trips.
func (r *budgetRepo) awaiting(ctx context.Context, f domain.BudgetLedgerFilter) ([]domain.BudgetLedgerAwaiting, bool,
	error) {
	out := []domain.BudgetLedgerAwaiting{}
	truncated := false
	if HasAllocationBudget() {
		rows, err := r.travel.QueryContext(ctx, `SELECT allocation_id, budget_line_id, country, DATE_FORMAT(start_date, '%Y-%m-%d'), status
			FROM allocation_budget WHERE status IN (?, ?) AND start_date BETWEEN ? AND ? ORDER BY start_date, allocation_id LIMIT ?`,
			domain.AllocationBudgetPending, domain.AllocationBudgetPendingLeadership, f.From, f.To, budgetLedgerTripMax+1)
		if err != nil {
			return nil, false, fmt.Errorf("budget.Ledger awaiting: %w", err)
		}
		for rows.Next() {
			var (
				a       domain.BudgetLedgerAwaiting
				line    sql.NullInt64
				country sql.NullString
			)
			if err := rows.Scan(&a.AllocationID, &line, &country, &a.StartDate, &a.Status); err != nil {
				rows.Close()
				return nil, false, fmt.Errorf("budget.Ledger awaiting scan: %w", err)
			}
			a.BudgetLineID, a.Country = nullInt(line), nullStr(country)
			out = append(out, a)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, false, fmt.Errorf("budget.Ledger awaiting rows: %w", err)
		}
	}
	if HasBudgetApproval() {
		rows, err := r.travel.QueryContext(ctx, `SELECT t.job_number, COALESCE(t.allocation_id, ''), tb.budget_line_id, `+dashboardTripCountry+`,
				DATE_FORMAT(t.start_date, '%Y-%m-%d')`+budgetTripFrom+`
			WHERE tb.approval_status = ? AND DATE(t.start_date) BETWEEN ? AND ? AND `+budgetTripCountsSQL+`
			ORDER BY t.start_date, t.job_number LIMIT ?`, domain.BudgetApprovalPending, f.From, f.To, budgetLedgerTripMax+1)
		if err != nil {
			return nil, false, fmt.Errorf("budget.Ledger awaiting trips: %w", err)
		}
		for rows.Next() {
			var (
				a       domain.BudgetLedgerAwaiting
				job     string
				line    sql.NullInt64
				country sql.NullString
			)
			if err := rows.Scan(&job, &a.AllocationID, &line, &country, &a.StartDate); err != nil {
				rows.Close()
				return nil, false, fmt.Errorf("budget.Ledger awaiting trips scan: %w", err)
			}
			a.JobNumber, a.BudgetLineID, a.Country, a.Status = &job, nullInt(line), nullStr(country), domain.AllocationBudgetPending
			out = append(out, a)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, false, fmt.Errorf("budget.Ledger awaiting trips rows: %w", err)
		}
	}
	if len(out) > budgetLedgerTripMax {
		truncated, out = true, out[:budgetLedgerTripMax]
	}
	return out, truncated, nil
}

// travelCosts adds the invoice and per diem sums of the range's trips.
func (r *budgetRepo) travelCosts(ctx context.Context, f domain.BudgetLedgerFilter,
	sums map[budgetCostKey]float64) error {
	queries := []struct{ source, q string }{
		{domain.DashboardCostInvoice, `SELECT t.job_number, UPPER(TRIM(COALESCE(i.invoice_currency, ''))), SUM(i.invoice_amount)
			FROM invoice AS i
			JOIN travel AS t ON i.job_number = t.job_number
			LEFT JOIN inv_cost_type AS ct ON i.inv_cost_type_id = ct.id
			WHERE DATE(t.start_date) BETWEEN ? AND ?
				AND ` + budgetTripCountsSQL + `
				AND ` + budgetInvoiceProcessedSQL + `
				AND ` + costInvoiceTypeSQL + `
			GROUP BY t.job_number, UPPER(TRIM(COALESCE(i.invoice_currency, '')))`},
		{domain.DashboardCostPerDiem, `SELECT t.job_number, UPPER(TRIM(COALESCE(pp.payment_currency, ''))), SUM(pp.payment_amount)
			FROM perdiem_payment AS pp
			JOIN travel AS t ON pp.job_number = t.job_number
			WHERE DATE(t.start_date) BETWEEN ? AND ?
				AND ` + budgetTripCountsSQL + `
				AND ` + budgetPerDiemProcessedSQL + `
			GROUP BY t.job_number, UPPER(TRIM(COALESCE(pp.payment_currency, '')))`},
	}
	for _, s := range queries {
		rows, err := r.travel.QueryContext(ctx, s.q, f.From, f.To)
		if err != nil {
			return fmt.Errorf("budget.Ledger %s: %w", s.source, err)
		}
		for rows.Next() {
			var (
				job, cur string
				amt      sql.NullFloat64
			)
			if err := rows.Scan(&job, &cur, &amt); err != nil {
				rows.Close()
				return fmt.Errorf("budget.Ledger %s scan: %w", s.source, err)
			}
			sums[budgetCostKey{job, s.source, cur}] += amt.Float64
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return fmt.Errorf("budget.Ledger %s rows: %w", s.source, err)
		}
	}
	return nil
}

// budgetExpenseSources are the expense_app tables behind each source.
var budgetExpenseSources = []struct{ source, table, status, ccCols string }{
	{domain.DashboardCostCard, "cc_txn", budgetCardProcessedSQL, costCardCCCols},
	{domain.DashboardCostClaim, "expense_claims", budgetClaimProcessedSQL, costClaimCCCols},
}

// expenseCosts adds the card and claim sums of jobs to sums and returns the
// travel spend with no job number, by source, month and currency.
func (r *budgetRepo) expenseCosts(ctx context.Context, f domain.BudgetLedgerFilter, jobs []string,
	sums map[budgetCostKey]float64) ([]domain.BudgetLedgerUnassigned, error) {
	// A card billed in USD reports USD and its billed amount.
	money := func(cur string, amt float64, ccCur string, ccAmt float64) (string, float64) {
		if ccCur == "USD" {
			return "USD", ccAmt
		}
		return cur, amt
	}
	// SQL IN ignores case, so a row may spell the job number differently from
	// the trip. Costs are keyed by the trip's own job number.
	canon := make(map[string]string, len(jobs))
	for _, j := range jobs {
		canon[strings.ToUpper(strings.TrimSpace(j))] = j
	}
	for _, s := range budgetExpenseSources {
		for start := 0; start < len(jobs); start += travelInChunk {
			chunk := jobs[start:min(start+travelInChunk, len(jobs))]
			rows, err := r.expense.QueryContext(ctx, `SELECT TRIM(c.travel_job_number), UPPER(TRIM(COALESCE(c.txn_currency, ''))),
					c.txn_amount, `+s.ccCols+`
				FROM `+s.table+` AS c
				WHERE TRIM(c.travel_job_number) IN (`+Placeholders(len(chunk))+`) AND `+s.status, Args(chunk)...)
			if err != nil {
				return nil, fmt.Errorf("budget.Ledger %s: %w", s.source, err)
			}
			for rows.Next() {
				var (
					job, cur, ccCur string
					amt, ccAmt      sql.NullFloat64
				)
				if err := rows.Scan(&job, &cur, &amt, &ccCur, &ccAmt); err != nil {
					rows.Close()
					return nil, fmt.Errorf("budget.Ledger %s scan: %w", s.source, err)
				}
				trip, ok := canon[strings.ToUpper(strings.TrimSpace(job))]
				if !ok {
					continue
				}
				c, a := money(cur, amt.Float64, ccCur, ccAmt.Float64)
				sums[budgetCostKey{trip, s.source, c}] += a
			}
			err = rows.Err()
			rows.Close()
			if err != nil {
				return nil, fmt.Errorf("budget.Ledger %s rows: %w", s.source, err)
			}
		}
	}
	if !f.Unassigned {
		return nil, nil
	}
	type key struct{ source, month, currency string }
	acc := map[key]float64{}
	rangeSQL, rangeArgs := dashboardRangeWhere("c.txn_date", domain.DashboardCostLinesFilter{From: f.From, To: f.To})
	for _, s := range budgetExpenseSources {
		args := append(append([]any{}, rangeArgs...), dashboardTravelCategory)
		rows, err := r.expense.QueryContext(ctx, `SELECT DATE_FORMAT(c.txn_date, '%Y-%m'), UPPER(TRIM(COALESCE(c.txn_currency, ''))),
				c.txn_amount, `+s.ccCols+`
			FROM `+s.table+` AS c
			LEFT JOIN expense_type AS et ON et.id = c.expense_type_id
			LEFT JOIN expense_category AS ec ON ec.id = et.expense_category_id
			WHERE `+rangeSQL+` AND `+s.status+`
				AND (c.travel_job_number IS NULL OR TRIM(c.travel_job_number) = '')
				AND ec.expense_category LIKE ?`, args...)
		if err != nil {
			return nil, fmt.Errorf("budget.Ledger unassigned %s: %w", s.source, err)
		}
		for rows.Next() {
			var (
				month, cur, ccCur string
				amt, ccAmt        sql.NullFloat64
			)
			if err := rows.Scan(&month, &cur, &amt, &ccCur, &ccAmt); err != nil {
				rows.Close()
				return nil, fmt.Errorf("budget.Ledger unassigned %s scan: %w", s.source, err)
			}
			c, a := money(cur, amt.Float64, ccCur, ccAmt.Float64)
			acc[key{s.source, month, c}] += a
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, fmt.Errorf("budget.Ledger unassigned %s rows: %w", s.source, err)
		}
	}
	out := make([]domain.BudgetLedgerUnassigned, 0, len(acc))
	for k, v := range acc {
		out = append(out,
			domain.BudgetLedgerUnassigned{Source: k.source, Month: k.month, Currency: k.currency, Amount: budgetRound(v)})
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Month != b.Month {
			return a.Month < b.Month
		}
		if a.Source != b.Source {
			return a.Source < b.Source
		}
		return a.Currency < b.Currency
	})
	return out, nil
}
