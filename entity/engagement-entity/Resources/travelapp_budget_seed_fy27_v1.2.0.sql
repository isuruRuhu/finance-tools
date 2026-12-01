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

-- FY27 travel budget seed. Idempotent: the year, lines and rules are skipped when
-- they exist, so a re-run never overwrites Finance's edits in Settings. Needs a user that reads allocation_db and
-- writes travelapp. Run after travelapp_table_update_v1.2.2.sql: every line then has
-- approval_required OFF (the default), and owners and approval are set in Settings.

INSERT INTO travelapp.budget_year (budget_year, start_date, end_date, is_active)
VALUES (2027, '2027-01-01', '2027-12-31', 1)
ON DUPLICATE KEY UPDATE budget_year = budget_year;

INSERT INTO travelapp.budget_line (budget_year, code, function_name, sub_function, amount_usd, sort_order) VALUES
  (2027, 'COS_NONREC', 'Non-Recurring Revenue COS', 'Direct delivery travel, non-recurring', 180000.00, 10),
  (2027, 'COS_REC', 'Recurring Revenue COS', 'Direct delivery travel, recurring', 520000.00, 20),
  (2027, 'SALES_APAC', 'Sales', 'APAC', 60000.00, 30),
  (2027, 'SALES_EU', 'Sales', 'EU', 75000.00, 40),
  (2027, 'SALES_LATAM', 'Sales', 'LATAM', 40000.00, 50),
  (2027, 'SALES_ME', 'Sales', 'ME', 30500.00, 60),
  (2027, 'SALES_NA', 'Sales', 'NA', 50000.00, 70),
  (2027, 'SALES_AFRICA', 'Sales', 'AFRICA', 42500.00, 80),
  (2027, 'SALES_CHANNEL', 'Sales', 'Channel Team', 60000.00, 90),
  (2027, 'SALES_ENG', 'Sales', 'Sales Engineering', 45000.00, 100),
  (2027, 'SALES_CENTRAL', 'Sales', 'Central Sales Team', 45000.00, 110),
  (2027, 'RND_AGENT_API', 'Research and Development', 'Agent & API Management', 50000.00, 120),
  (2027, 'RND_INTEGRATION', 'Research and Development', 'Integration Product', 50000.00, 130),
  (2027, 'RND_IAM', 'Research and Development', 'IAM Product', 50000.00, 140),
  (2027, 'RND_DEV_PLATFORM', 'Research and Development', 'Developer Platform', 50000.00, 150),
  (2027, 'RND_ALLIANCES', 'Research and Development', 'Technology Alliances & Solutions', 25000.00, 160),
  (2027, 'RND_CHOREO', 'Research and Development', 'Choreo Cloud', 25000.00, 170),
  (2027, 'RND_TRAVEL', 'Research and Development', 'R&D travel', 100000.00, 180),
  (2027, 'GA_BOARD', 'General Administration', 'Board meeting travel', 500000.00, 190),
  (2027, 'GA_SENIOR', 'General Administration', 'Senior leadership meetings', 455000.00, 200),
  (2027, 'GA_GENERAL', 'General Administration', 'General corporate team travel', 732000.00, 210),
  (2027, 'MKT_TRAVEL', 'Marketing', 'Marketing travel', 15000.00, 220)
ON DUPLICATE KEY UPDATE budget_year = budget_year;

-- Allocation type rules, one per allocation type name (every id with that name).
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'SALES_APAC' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Sales - APAC' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'GA_GENERAL' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Admin - General' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'GA_GENERAL' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Admin&HR - Office Rotation' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'GA_SENIOR' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Senior Leadership Travel' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'GA_SENIOR' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Planning Group Meeting' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'SALES_EU' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Sales - EU' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'SALES_LATAM' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Sales - LATAM' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'COS_NONREC' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Consulting - Product Specialist' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'SALES_CHANNEL' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Channel Sales' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'SALES_ENG' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Solution Architecture Routine Customer Visit' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'SALES_EU' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'EU Funded Event' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'COS_NONREC' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Customer Success - Integration - Office Rotation' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'COS_NONREC' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'QSP' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'SALES_CHANNEL' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Channel Sales - APAC' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'GA_GENERAL' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Corporate BU Funded Event' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'COS_NONREC' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Customer Success' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'SALES_CHANNEL' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Channel Sales - US' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'GA_GENERAL' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Business Operations' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'COS_NONREC' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Consulting - Product Specialist - FoC' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'SALES_APAC' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'APAC Funded Event' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'SALES_AFRICA' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Africa Funded Event' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'SALES_ENG' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Solution Review' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'SALES_ENG' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Solution Architecture' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'SALES_EU' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Sales - UK' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'SALES_LATAM' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'LATAM Funded Event' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'RND_AGENT_API' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'AI BU Funded Event' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'RND_IAM' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'IAM - Conferences / Summits' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'COS_REC' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Customer Success - Managed Services' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'SALES_NA' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Sales - US North East' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'COS_NONREC' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Customer Success - Corporate' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'MKT_TRAVEL' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'IAM - Marketing General' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'SALES_CENTRAL' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Sales - Office Rotation' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'COS_REC' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Customer Success - Integration - APIM Support' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'GA_GENERAL' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'HR - General' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'COS_NONREC' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Training' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'COS_NONREC' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Customer Success - IAM' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'SALES_CHANNEL' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Channel Sales - UK' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'MKT_TRAVEL' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'SDR - Marketing General' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'COS_REC' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Support Related Customer Firefighting' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'RND_IAM' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'IAM BU Funded Event' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'RND_CHOREO' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Choreo BU Funded Event' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'SALES_NA' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Sales - US West' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'GA_SENIOR' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Engineering - Leadership Meeting' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'COS_NONREC' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Training Related Customer Firefighting' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'GA_GENERAL' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Finance - General' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'RND_IAM' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'IAM - Product Feature Development' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'COS_NONREC' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Consulting Related Customer Firefighting' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'COS_NONREC' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Consulting - Operational Specialist' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'SALES_CENTRAL' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Sales Bootcamp' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'SALES_ENG' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Solution Architecture - APAC' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'SALES_CHANNEL' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Channel Sales - LATAM' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'SALES_CHANNEL' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Channel Sales - CHANNEL SALES' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'GA_GENERAL' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Security' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'GA_GENERAL' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'CTO - General' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'COS_NONREC' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Consulting - Onboarding Services' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'COS_NONREC' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Consulting - Product Specialist-POC' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'MKT_TRAVEL' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'AI - Marketing General' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'MKT_TRAVEL' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'API BU - Marketing General' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'SALES_NA' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'North America Funded Event' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'RND_AGENT_API' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'NonRnD Pool - APIM' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'SALES_ENG' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Solution Architecture - Office rotation' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'SALES_NA' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Sales - US South' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'SALES_ENG' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Pre-sale Support' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'SALES_AFRICA' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Sales - Africa' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'COS_NONREC' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Customer Success - Integration - General' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'COS_NONREC' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Customer Success - Integration - Lead' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'GA_GENERAL' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Legal - General' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'COS_NONREC' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Deployment Configuration Review' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'COS_NONREC' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Consulting - Technology Area Specialist' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'RND_IAM' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Innovation-IAM' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'RND_CHOREO' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Innovation-Choreo' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'SALES_ENG' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Solution Architecture - US North East' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'SALES_ENG' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Solution Architecture - LATAM' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'COS_NONREC' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Integration - CS - Migrations' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'MKT_TRAVEL' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Corporate - Marketing General' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'RND_IAM' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Documentation-IAM' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'COS_NONREC' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Customer Success - IAM - Office Rotation' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'GA_GENERAL' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Finance - Office Rotation' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'MKT_TRAVEL' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'AI BU - Marketing General' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'SALES_ENG' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Solution Architecture - SME' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'COS_NONREC' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Consulting - Platform Architect' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'RND_ALLIANCES' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Solutions BU Funded Event' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'RND_INTEGRATION' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Integration - Product Feature Development' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'SALES_ENG' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Solution Architecture - EU' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'COS_NONREC' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Customer Success - WSO2 Digital' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'SALES_ENG' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Solution Architecture - US West' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;
INSERT INTO travelapp.budget_allocation_type_rule (allocation_type_id, rule_kind, line_code) SELECT aT.id, 'LINE', 'MKT_TRAVEL' FROM allocation_db.allocation_type AS aT WHERE aT.allocation_type = 'Corporate BU - Marketing General' ON DUPLICATE KEY UPDATE rule_kind = rule_kind;