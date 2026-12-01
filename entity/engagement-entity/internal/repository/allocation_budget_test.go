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
	sqlmock "github.com/DATA-DOG/go-sqlmock"

	"github.com/wso2-open-operations/finance-tools/entity/engagement-entity/internal/domain"
)

func budgetBulkRequest(_ any) domain.AllocationBulkRequest {
	return domain.AllocationBulkRequest{CreatedBy: "mgr@example.com",
		NewAllocations: []domain.AllocationInput{{Email: "jane@example.com", AllocationTypeID: 12, Status: "Active", ClearanceStatus: confirmed(),
			StartDate: "2027-02-01", EndDate: "2027-02-05", EngagementID: "E1", EngagementCode: "NWB",
			IsTravelRequired: "Yes", IsRecurring: "No"}}}
}

// expectBulkToTravelInsert expects everything up to the travel row and its job number.
func expectBulkToTravelInsert(m allocationMocks) {
	m.alloc.ExpectBegin()
	m.alloc.ExpectQuery(re("SELECT COUNT(*)")).WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(0))
	m.alloc.ExpectExec(re("INSERT INTO allocation (")).WillReturnResult(sqlmock.NewResult(0, 1))
	m.alloc.ExpectQuery(re("SELECT id FROM allocation")).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow("A1"))
	m.alloc.ExpectQuery(re("SELECT aT.allocation_type")).WithArgs("A1").WillReturnRows(
		sqlmock.NewRows([]string{"t", "c", "l", "cn", "p"}).AddRow("T", "DE", nil, "Acme", nil))
	m.travel.ExpectBegin()
	m.travel.ExpectExec(re("INSERT INTO travel (")).WillReturnResult(sqlmock.NewResult(0, 1))
	m.travel.ExpectQuery(re("SELECT job_number")).WillReturnRows(sqlmock.NewRows([]string{"j"}).AddRow("TRV-2027-02-0001"))
}
