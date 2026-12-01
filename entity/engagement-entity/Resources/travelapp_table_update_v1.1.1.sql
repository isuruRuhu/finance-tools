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

-- Exchange rates the Travel Costs dashboard has got from NetSuite, kept so they are asked for once.
-- Only month-end rates of past months are stored; delete a row to have it fetched again.
-- rate is units of the currency for 1 USD; 0 means NetSuite has no rate.
CREATE TABLE IF NOT EXISTS travelapp.dashboard_fx_rate (
    currency   VARCHAR(8)  NOT NULL,
    rate_date  DATE        NOT NULL,
    rate       DOUBLE      NOT NULL,
    fetched_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    PRIMARY KEY (currency, rate_date)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4;
