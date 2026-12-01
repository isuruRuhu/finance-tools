-- Copyright (c) 2026 WSO2 LLC. (https://www.wso2.com).
--
-- WSO2 LLC. licenses this file to you under the Apache License,
-- Version 2.0 (the "License"); you may not use this file except
-- in compliance with the License.
-- You may obtain a copy of the License at
--
-- http://www.apache.org/licenses/LICENSE-2.0
--
-- Unless required by applicable law or agreed to in writing,
-- software distributed under the License is distributed on an
-- "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY
-- KIND, either express or implied. See the License for the
-- specific language governing permissions and limitations


-- v1.2.3: budget approval keyed by allocation, and the leadership approvers.
-- Additive only: two new tables, nothing is altered, so it is safe to run
-- twice. Run after v1.2.2.
--
-- The trip (and its job number) is created only after the budget is approved,
-- so the pending decision belongs to the allocation, not to a trip.
-- travel_budget cannot hold it: its primary key is the job number.

CREATE TABLE IF NOT EXISTS travelapp.allocation_budget (
  allocation_id VARCHAR(255) CHARACTER SET latin1 NOT NULL PRIMARY KEY,
  status VARCHAR(20) NOT NULL,                       -- NoLine, Pending, PendingLeadership, Approved, Rejected, Withdrawn
  budget_year SMALLINT UNSIGNED NULL,
  budget_line_id INT UNSIGNED NULL,
  allocation_type_id INT NULL,
  engagement_id VARCHAR(255) NOT NULL,
  traveller_email VARCHAR(255) NOT NULL,
  start_date DATE NOT NULL,
  end_date DATE NOT NULL,
  country VARCHAR(100) NULL,
  allocation_type VARCHAR(255) NULL,
  customer_name VARCHAR(255) NULL,
  added_by VARCHAR(255) NOT NULL,                    -- the allocator: the CC of the emails (nobody but a super admin changes a line)
  over_budget TINYINT(1) NOT NULL DEFAULT 0,
  breakdown_json TEXT NULL,                          -- the figures the deciding server computed
  owner_decided_by VARCHAR(255) NULL,
  owner_decided_at DATETIME NULL,
  leadership_decided_by VARCHAR(255) NULL,
  leadership_decided_at DATETIME NULL,
  rejected_stage VARCHAR(10) NULL,                   -- OWNER or LEADERSHIP
  decision_reason VARCHAR(500) NULL,
  job_number VARCHAR(255) CHARACTER SET latin1 NULL, -- set when the trip is created
  fingerprint CHAR(64) NULL,                         -- hash of the trip inputs the approvers were asked about
  state_seq INT UNSIGNED NOT NULL DEFAULT 0,         -- +1 on every status change: status#state_seq names one state
  notified_key VARCHAR(40) NULL,                     -- the state (status#state_seq) whose email was sent
  notified_at DATETIME NULL,
  confirm_notified_key VARCHAR(40) NULL,             -- the Approved state whose allocation confirmation email was sent (tracked apart from notified_key)
  notify_claim CHAR(36) NULL,                        -- a sender that is about to email the current state
  notify_claim_at DATETIME NULL,
  created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_by VARCHAR(255) NULL,
  updated_at DATETIME NULL,
  INDEX idx_allocation_budget_status (status, budget_line_id),
  INDEX idx_allocation_budget_type (allocation_type_id, status),
  INDEX idx_allocation_budget_job (job_number),
  INDEX idx_allocation_budget_start (start_date)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

-- Leadership approve a trip that takes its line over budget, after the owner.
-- One list, any one of them approves. Set in Preferences, not in this script.
CREATE TABLE IF NOT EXISTS travelapp.budget_leadership_approver (
  email VARCHAR(255) NOT NULL PRIMARY KEY,
  added_by VARCHAR(255) NULL,
  added_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
