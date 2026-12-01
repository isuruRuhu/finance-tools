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

-- Travel budgets: the six tables, created in their final shape. Every statement is CREATE TABLE IF NOT EXISTS, so a
-- second run changes nothing, and a database that already ran the earlier budget scripts (v1.2.0 to v1.2.3, as
-- staging did) needs nothing from this one. No data is inserted: the lines and amounts are loaded separately.
-- There is no table of years: a budget year is the calendar year of a trip's start date and exists when it has lines.

-- One budget line per year. code is stable across years.
CREATE TABLE IF NOT EXISTS travelapp.budget_line (
  id INT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
  budget_year SMALLINT UNSIGNED NOT NULL,
  code VARCHAR(40) NOT NULL,
  function_name VARCHAR(100) NOT NULL,
  sub_function VARCHAR(150) NOT NULL,
  amount_usd DECIMAL(14,2) NOT NULL DEFAULT 0,
  status VARCHAR(16) NOT NULL DEFAULT 'Active', -- Active | Retired
  sort_order INT NOT NULL DEFAULT 0,
  approval_required TINYINT(1) NOT NULL DEFAULT 0, -- the owners must approve a trip on this line (needs at least one owner)
  created_by VARCHAR(255) NULL,
  created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_by VARCHAR(255) NULL,
  updated_at DATETIME NULL,
  UNIQUE KEY uq_budget_line_year_code (budget_year, code),
  INDEX idx_budget_line_year (budget_year, status)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4;

-- The owners of a line, by work email (names and photos come from HR).
CREATE TABLE IF NOT EXISTS travelapp.budget_line_holder (
  line_id INT UNSIGNED NOT NULL,
  email VARCHAR(255) NOT NULL,
  PRIMARY KEY (line_id, email)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4;

-- The budget line and year of a trip, for spend. job_number matches travel.job_number (latin1); no foreign key.
CREATE TABLE IF NOT EXISTS travelapp.travel_budget (
  job_number VARCHAR(255) CHARACTER SET latin1 NOT NULL PRIMARY KEY,
  budget_year SMALLINT UNSIGNED NULL,
  budget_line_id INT UNSIGNED NULL,
  rate_date DATE NOT NULL,
  created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_by VARCHAR(255) NULL,
  updated_at DATETIME NULL,
  INDEX idx_travel_budget_line (budget_line_id),
  INDEX idx_travel_budget_year (budget_year, budget_line_id)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4;

-- Allocation type -> budget line rule (LINE | NONE). allocation_type_id is an allocation_db id: no cross-schema foreign key.
CREATE TABLE IF NOT EXISTS travelapp.budget_allocation_type_rule (
  allocation_type_id INT NOT NULL PRIMARY KEY,
  rule_kind VARCHAR(12) NOT NULL,
  line_code VARCHAR(40) NULL,
  updated_by VARCHAR(255) NULL,
  updated_at DATETIME NULL
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4;

-- The budget decision of an allocation. The trip (and its job number) is created only after the budget is approved,
-- so the pending decision belongs to the allocation, not to a trip.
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
  added_by VARCHAR(255) NOT NULL,                    -- the allocator: the CC of the emails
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

-- The approvers who approve a trip that takes its line over budget, after the owner. One list, any one of them
-- approves. Set in Preferences, not in this script.
CREATE TABLE IF NOT EXISTS travelapp.budget_leadership_approver (
  email VARCHAR(255) NOT NULL PRIMARY KEY,
  added_by VARCHAR(255) NULL,
  added_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
