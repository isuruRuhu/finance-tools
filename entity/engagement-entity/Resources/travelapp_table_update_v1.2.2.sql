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

-- v1.2.2: budget owner approval. Additive only. Run once: MySQL has no
-- ADD COLUMN IF NOT EXISTS, so a second run fails with "Duplicate column name"
-- and changes nothing.
-- approval_required is OFF for every line. A line can require approval only
-- when it has at least one owner (budget_line_holder), which the app enforces,
-- so owners and the switch are set in Settings, not here.
ALTER TABLE travelapp.budget_line
  ADD COLUMN approval_required TINYINT(1) NOT NULL DEFAULT 0;

-- Approval of a trip by the owners of its line: NULL (none needed), Pending,
-- Approved or Rejected. Trips that exist today keep NULL.
ALTER TABLE travelapp.travel_budget
  ADD COLUMN approval_status VARCHAR(10) NULL,
  ADD COLUMN approval_decided_by VARCHAR(255) NULL,
  ADD COLUMN approval_decided_at DATETIME NULL,
  ADD COLUMN approval_reason VARCHAR(500) NULL,
  ADD INDEX idx_travel_budget_approval (approval_status, budget_line_id);
