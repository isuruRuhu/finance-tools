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

-- v1.2.1: several holders per budget line, stored as work emails.
-- For databases that already ran the old v1.2.0 (staging). The old holder_name and
-- holder_email columns of budget_line stay in place; the code no longer reads or writes them.
CREATE TABLE IF NOT EXISTS travelapp.budget_line_holder (
  line_id INT UNSIGNED NOT NULL,
  email VARCHAR(255) NOT NULL,
  PRIMARY KEY (line_id, email)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4;
