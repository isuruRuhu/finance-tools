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
	"log/slog"
	"strings"

	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/apierror"
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/clients/engagemententity"
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/domain"
)

// SettingsService is the Settings screen: Allocation Roles and Travel
// Roles (Role Settings), Partners and Allocation Types.
type SettingsService interface {
	RoleSettings(ctx context.Context, p domain.Perms, app domain.App) (domain.RoleSettings, error)
	UpdateRolePrivileges(ctx context.Context, p domain.Perms, app domain.App, roleID int, privilegeIDs []int) (domain.RoleSettingsRole, error)

	AllocationTypes(ctx context.Context, p domain.Perms, engagementTypeID int,
		search string) ([]domain.ReferenceAllocationType, error)
	CreateAllocationType(ctx context.Context, p domain.Perms, in domain.SettingsAllocationTypeInput) (domain.ReferenceAllocationType, error)
	UpdateAllocationType(ctx context.Context, p domain.Perms, id int, in domain.SettingsAllocationTypeInput) (domain.ReferenceAllocationType, error)
	DeleteAllocationType(ctx context.Context, p domain.Perms, id int) error
}

type settingsService struct {
	entity         EngagementEntityAPI
	refs           ReferenceService
	onRolesChanged func(domain.App)
	// typeLines is nil while travel budgets are off.
	typeLines TypeLineRules
}

// TypeLineRules is what allocation type settings need of Travel Budgets: a type
// must have its line, so one is required when a type is created or edited.
type TypeLineRules interface {
	// CheckTypeLine rejects a code that is not a line ("" is rejected too).
	CheckTypeLine(ctx context.Context, code string) error
	// TypeLineCode is the code of the type's line, "" when it has none.
	TypeLineCode(ctx context.Context, allocationTypeID int) string
	// SaveTypeLine maps the type to the line (a super admin of both apps only).
	SaveTypeLine(ctx context.Context, p domain.Perms, allocationTypeID int, code string) error
	// LinesAccepted says whether a save handles a line at all: only while the entity is applying budgets (the
	// condition that puts the budgets object in /user-info), so a screen that shows no line field never gets a 400.
	LinesAccepted(ctx context.Context) bool
	// LinesRequired says whether a type must have a line now: from the entity's go-live instant only, so before
	// it a webapp without the line field can still create and edit types.
	LinesRequired(ctx context.Context) bool
}

// NewSettingsServiceWithBudgets is NewSettingsServiceWithRoleHook plus the
// travel budget line of an allocation type, required while budgets are on
// (rules nil: budgets are off and nothing changes).
func NewSettingsServiceWithBudgets(entity EngagementEntityAPI, refs ReferenceService, onRolesChanged func(domain.App),
	rules TypeLineRules) SettingsService {
	return &settingsService{entity: entity, refs: refs, onRolesChanged: onRolesChanged, typeLines: rules}
}

// NewSettingsService constructs a SettingsService. refs is invalidated
// after an allocation type write.
func NewSettingsService(entity EngagementEntityAPI, refs ReferenceService) SettingsService {
	return &settingsService{entity: entity, refs: refs}
}

// NewSettingsServiceWithRoleHook is NewSettingsService plus a hook run after
// a role's privileges are saved (the access service drops its cached role
// table, so the change applies at once).
func NewSettingsServiceWithRoleHook(entity EngagementEntityAPI, refs ReferenceService, onRolesChanged func(domain.App)) SettingsService {
	return &settingsService{entity: entity, refs: refs, onRolesChanged: onRolesChanged}
}

// bothSuperAdmins reports whether the caller is in both the Allocations and
// the Travel super admin groups: Role Settings and Travel Budgets settings
// are for such a person only.
func bothSuperAdmins(p domain.Perms) bool {
	return domain.HasRole(p.AllocRoles, domain.AllocationsSuperAdminGroup) && domain.HasRole(p.TravelRoles,
		domain.TravelSuperAdminGroup)
}

// settingsRolePrivilege is each app's Role Settings privilege: Allocations
// 23, Travel 29, and only for a person in both super admin groups.
func settingsRoleAccess(p domain.Perms, app domain.App) error {
	if !bothSuperAdmins(p) {
		return engagementForbidden()
	}
	switch app {
	case domain.AppAllocations:
		if p.Alloc.Has(23) {
			return nil
		}
	case domain.AppTravel:
		if p.Travel.Has(29) {
			return nil
		}
	default:
		return &apierror.NotFoundError{Msg: "Unknown app: must be allocations or travel."}
	}
	return engagementForbidden()
}

func (s *settingsService) RoleSettings(ctx context.Context, p domain.Perms, app domain.App) (domain.RoleSettings, error) {
	if err := settingsRoleAccess(p, app); err != nil {
		return domain.RoleSettings{}, err
	}
	l, err := s.entity.RoleSettings(ctx, app)
	if err != nil {
		return domain.RoleSettings{}, err
	}
	out := domain.RoleSettings{Roles: make([]domain.RoleSettingsRole, 0, len(l.Roles)), Privileges: make([]domain.RoleSettingsPrivilege, 0, len(l.Privileges))}
	for _, r := range l.Roles {
		ids := r.PrivilegeIDs
		if ids == nil {
			ids = []int{}
		}
		out.Roles = append(out.Roles, domain.RoleSettingsRole{ID: r.ID, Name: r.Name, PrivilegeIDs: ids})
	}
	for _, pr := range l.Privileges {
		out.Privileges = append(out.Privileges, domain.RoleSettingsPrivilege(pr))
	}
	return out, nil
}

// UpdateRolePrivileges replaces a role's privileges (legacy PATCH
// role-privileges with the privilege audit log). The backend's
// role-privilege cache keeps the old grants for up to a minute.
func (s *settingsService) UpdateRolePrivileges(ctx context.Context, p domain.Perms, app domain.App, roleID int, privilegeIDs []int) (domain.RoleSettingsRole, error) {
	if err := settingsRoleAccess(p, app); err != nil {
		return domain.RoleSettingsRole{}, err
	}
	if privilegeIDs == nil {
		return domain.RoleSettingsRole{}, engagementValidation("privilegeIds is required.")
	}
	r, err := s.entity.RoleReplacePrivileges(ctx, app, roleID, privilegeIDs, p.Email)
	if err != nil {
		return domain.RoleSettingsRole{}, err
	}
	if s.onRolesChanged != nil {
		s.onRolesChanged(app)
	}
	if r.PrivilegeIDs == nil {
		r.PrivilegeIDs = []int{}
	}
	return domain.RoleSettingsRole{ID: r.ID, Name: r.Name, PrivilegeIDs: r.PrivilegeIDs}, nil
}

// ── Partners ─────────────────────────────────────────────────────────────────

// ── Allocation types ─────────────────────────────────────────────────────────

// AllocationTypes lists the Active types for the settings screen (optionally of one engagement type, matching
// search on name, department or code): Allocations 25, or, while the budgets are on,
// a budget admin (super admin of both apps) who sets the lines. A super admin of one app alone is refused
// here, whatever the route gate lets through; with the budgets off only Allocations 25 passes.
func (s *settingsService) AllocationTypes(ctx context.Context, p domain.Perms, engagementTypeID int,
	search string) ([]domain.ReferenceAllocationType, error) {
	if !typeEditor(p) && !(s.typeLines != nil && budgetAdmin(p)) {
		return nil, engagementForbidden()
	}
	ts, err := s.entity.AllocationTypes(ctx, engagemententity.AllocationTypeFilter{EngagementTypeID: engagementTypeID, Status: "Active"})
	if err != nil {
		return nil, err
	}
	q := strings.ToLower(strings.TrimSpace(search))
	out := []domain.ReferenceAllocationType{}
	for _, t := range ts {
		if q != "" && !strings.Contains(strings.ToLower(t.AllocationTypeName), q) &&
			!strings.Contains(strings.ToLower(engagementVal(t.Department)), q) &&
			!strings.Contains(strings.ToLower(engagementVal(t.DefaultEngagementCode)), q) {
			continue
		}
		out = append(out, refAllocationType(t))
	}
	return out, nil
}

func settingsTypeFields(p domain.Perms, in domain.SettingsAllocationTypeInput) engagemententity.SettingsAllocationTypeFields {
	return engagemententity.SettingsAllocationTypeFields{
		EngagementTypeID: in.EngagementTypeID, AllocationTypeName: in.AllocationTypeName, DefaultEngagementCode: in.DefaultEngagementCode,
		EngagementCodeSuffix: in.EngagementCodeSuffix, Department: in.Department, EmailToAllocations: in.EmailToAllocations,
		Color: in.Color, Actor: p.Email,
	}
}

// lineCode is the budget line code sent with a type, "" when none.
func lineCode(in domain.SettingsAllocationTypeInput) string {
	if in.BudgetLineCode == nil {
		return ""
	}
	return strings.TrimSpace(*in.BudgetLineCode)
}

const settingsTypeLineRequired = "Choose the travel budget line of the allocation type."

// typeEditor reports whether the caller holds Allocations 25, the privilege to edit allocation
// types. A budget admin without it reaches the type settings only to set the budget line.
func typeEditor(p domain.Perms) bool { return p.Alloc.Has(25) }

// sameTypeFields reports whether an edit leaves every field but the budget line as it is.
func sameTypeFields(cur engagemententity.AllocationType, in domain.SettingsAllocationTypeInput) bool {
	return cur.EngagementTypeID == in.EngagementTypeID && cur.AllocationTypeName == in.AllocationTypeName &&
		engagementVal(cur.DefaultEngagementCode) == in.DefaultEngagementCode && engagementVal(cur.EngagementCodeSuffix) == in.EngagementCodeSuffix &&
		engagementVal(cur.Department) == in.Department && engagementVal(cur.EmailToAllocations) == in.EmailToAllocations &&
		engagementVal(cur.Color) == in.Color
}

func (s *settingsService) CreateAllocationType(ctx context.Context, p domain.Perms, in domain.SettingsAllocationTypeInput) (domain.ReferenceAllocationType, error) {
	if !typeEditor(p) {
		return domain.ReferenceAllocationType{}, engagementForbidden() // a budget admin without 25 only sets lines
	}
	code := lineCode(in)
	useLine := s.typeLines != nil && s.typeLines.LinesAccepted(ctx) // else the line is ignored: the screen shows no line field
	if useLine && code == "" && !s.typeLines.LinesRequired(ctx) {
		useLine = false // before go-live a type may be created without a line, and the line set later
	}
	if useLine {
		// From go-live a new allocation type must have its budget line. Everything is checked before the
		// type is saved, so a type without a line is not left behind by a refusal.
		if !budgetAdmin(p) {
			return domain.ReferenceAllocationType{}, engagementForbidden()
		}
		if code == "" {
			return domain.ReferenceAllocationType{}, budgetBad(settingsTypeLineRequired)
		}
		if err := s.typeLines.CheckTypeLine(ctx, code); err != nil {
			return domain.ReferenceAllocationType{}, err
		}
	}
	t, err := s.entity.SettingsCreateAllocationType(ctx, settingsTypeFields(p, in))
	if err != nil {
		return domain.ReferenceAllocationType{}, err
	}
	s.refs.Invalidate()
	if useLine {
		if err := s.typeLines.SaveTypeLine(ctx, p, t.ID, code); err != nil {
			// The line could not be saved after all: do not leave a type with no line behind.
			if derr := s.entity.SettingsDeleteAllocationType(ctx, t.ID, p.Email); derr != nil {
				slog.ErrorContext(ctx, "allocation type created without its budget line and not removed", "type", t.ID, "err", derr)
			}
			s.refs.Invalidate()
			return domain.ReferenceAllocationType{}, err
		}
	}
	return refAllocationType(t), nil
}

func (s *settingsService) UpdateAllocationType(ctx context.Context, p domain.Perms, id int, in domain.SettingsAllocationTypeInput) (domain.ReferenceAllocationType, error) {
	if !typeEditor(p) {
		// Only a budget admin gets this far, and only to change the line: every other field must be as it is.
		if !budgetAdmin(p) || s.typeLines == nil {
			return domain.ReferenceAllocationType{}, engagementForbidden()
		}
		types, err := s.entity.AllocationTypes(ctx, engagemententity.AllocationTypeFilter{})
		if err != nil {
			return domain.ReferenceAllocationType{}, err
		}
		var cur *engagemententity.AllocationType
		for i := range types {
			if types[i].ID == id {
				cur = &types[i]
			}
		}
		if cur == nil || !sameTypeFields(*cur, in) {
			return domain.ReferenceAllocationType{}, engagementForbidden()
		}
	}
	code, change := lineCode(in), false
	if s.typeLines != nil && s.typeLines.LinesAccepted(ctx) {
		current := s.typeLines.TypeLineCode(ctx, id)
		switch {
		case code == "":
			// Editing other fields. From go-live only a caller who can set a line is told to set one, and only
			// for a type that has none: nobody else is refused for what they cannot do. Before go-live nobody is.
			if current == "" && budgetAdmin(p) && s.typeLines.LinesRequired(ctx) {
				return domain.ReferenceAllocationType{}, budgetBad(settingsTypeLineRequired)
			}
		case code == current:
			// Unchanged: nothing to save, nothing to authorise.
		default:
			if !budgetAdmin(p) {
				return domain.ReferenceAllocationType{}, engagementForbidden()
			}
			if err := s.typeLines.CheckTypeLine(ctx, code); err != nil {
				return domain.ReferenceAllocationType{}, err
			}
			change = true
		}
	}
	var before *engagemententity.AllocationType
	if change { // kept to restore the type if its line cannot be saved
		types, err := s.entity.AllocationTypes(ctx, engagemententity.AllocationTypeFilter{})
		if err != nil {
			return domain.ReferenceAllocationType{}, err
		}
		for i := range types {
			if types[i].ID == id {
				before = &types[i]
			}
		}
	}
	written := settingsTypeFields(p, in)
	t, err := s.entity.SettingsUpdateAllocationType(ctx, id, written)
	if err != nil {
		return domain.ReferenceAllocationType{}, err
	}
	s.refs.Invalidate()
	if change {
		if err := s.typeLines.SaveTypeLine(ctx, p, id, code); err != nil {
			if before == nil {
				return domain.ReferenceAllocationType{}, errTypeSavedLineNot(ctx, id, err)
			}
			// The restore overwrites the whole type, so it runs only while the row still holds what this call stored
			// (t, as the entity normalised it): an edit by someone else in the meantime is kept (the entity cannot
			// make the restore conditional).
			if !s.typeStillHolds(ctx, id, t) {
				slog.WarnContext(ctx, "allocation type not restored after its budget line failed: it changed meanwhile", "type", id)
				s.refs.Invalidate()
				return domain.ReferenceAllocationType{}, errTypeSavedLineNot(ctx, id, err)
			}
			prev := settingsTypeFields(p, domain.SettingsAllocationTypeInput{EngagementTypeID: before.EngagementTypeID,
				AllocationTypeName: before.AllocationTypeName, DefaultEngagementCode: engagementVal(before.DefaultEngagementCode),
				EngagementCodeSuffix: engagementVal(before.EngagementCodeSuffix), Department: engagementVal(before.Department),
				EmailToAllocations: engagementVal(before.EmailToAllocations), Color: engagementVal(before.Color)})
			if _, rerr := s.entity.SettingsUpdateAllocationType(ctx, id, prev); rerr != nil {
				slog.ErrorContext(ctx, "allocation type changed and not restored after its budget line failed", "type", id, "err", rerr)
				s.refs.Invalidate()
				return domain.ReferenceAllocationType{}, errTypeSavedLineNot(ctx, id, err)
			}
			s.refs.Invalidate()
			return domain.ReferenceAllocationType{}, err
		}
	}
	return refAllocationType(t), nil
}

// typeStillHolds reports whether the type's row still holds stored, the row the update returned (the values as
// the entity normalised them, not as they were sent). It is false when the row cannot be read, so a restore is
// never made blind.
func (s *settingsService) typeStillHolds(ctx context.Context, id int, stored engagemententity.AllocationType) bool {
	types, err := s.entity.AllocationTypes(ctx, engagemententity.AllocationTypeFilter{})
	if err != nil {
		return false
	}
	for _, c := range types {
		if c.ID == id {
			return c.Status != "Deleted" && sameTypeRow(c, stored)
		}
	}
	return false
}

// sameTypeRow reports whether two rows of an allocation type hold the same editable fields.
func sameTypeRow(a, b engagemententity.AllocationType) bool {
	return a.EngagementTypeID == b.EngagementTypeID && a.AllocationTypeName == b.AllocationTypeName &&
		engagementVal(a.DefaultEngagementCode) == engagementVal(b.DefaultEngagementCode) &&
		engagementVal(a.EngagementCodeSuffix) == engagementVal(b.EngagementCodeSuffix) &&
		engagementVal(a.Department) == engagementVal(b.Department) &&
		engagementVal(a.EmailToAllocations) == engagementVal(b.EmailToAllocations) && engagementVal(a.Color) == engagementVal(b.Color)
}

// errTypeSavedLineNot is the error when the type's changes stayed but its budget line was not saved. The cause is
// logged, the admin is told what happened.
func errTypeSavedLineNot(ctx context.Context, id int, cause error) error {
	slog.ErrorContext(ctx, "allocation type saved but its budget line was not", "type", id, "err", cause)
	return &apierror.ConflictError{Msg: "The allocation type was saved but its budget line was not. Set the line again."}
}

func (s *settingsService) DeleteAllocationType(ctx context.Context, p domain.Perms, id int) error {
	if err := s.entity.SettingsDeleteAllocationType(ctx, id, p.Email); err != nil {
		return err
	}
	s.refs.Invalidate()
	return nil
}
