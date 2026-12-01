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

-- Exchange rates the Travel Costs dashboard has already got from NetSuite,
-- kept so they are asked for once and every backend pod uses the same ones.
-- Only month-end rates of past months are kept: they no longer change. The
-- Engagement App fills and reads this table by itself; nothing is entered by
-- hand. To make it fetch a rate again (after a correction in NetSuite),
-- delete that row.
--
-- rate is units of the currency for 1 USD, exactly as NetSuite gave it
-- (DOUBLE, so the stored number is the one that was used). 0 means NetSuite
-- answered that it has no rate for that currency on that date.
CREATE TABLE IF NOT EXISTS travelapp.dashboard_fx_rate (
    currency   VARCHAR(8)  NOT NULL,
    rate_date  DATE        NOT NULL,
    rate       DOUBLE      NOT NULL,
    fetched_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    PRIMARY KEY (currency, rate_date)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4;
