-- v1.2.1: several holders per budget line, stored as work emails.
-- For databases that already ran the old v1.2.0 (staging). The old holder_name and
-- holder_email columns of budget_line stay in place; the code no longer reads or writes them.
CREATE TABLE IF NOT EXISTS travelapp.budget_line_holder (
  line_id INT UNSIGNED NOT NULL,
  email VARCHAR(255) NOT NULL,
  PRIMARY KEY (line_id, email)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4;

-- Developer Platform: the Tooling sub-team of Corporate Engineering.
INSERT INTO travelapp.budget_team_rule (business_unit, department, team, line_code) SELECT 'CORPORATE', 'ENGINEERING', 'TOOLING', 'RND_DEV_PLATFORM' FROM DUAL WHERE NOT EXISTS (SELECT 1 FROM travelapp.budget_team_rule WHERE business_unit <=> 'CORPORATE' AND department <=> 'ENGINEERING' AND team <=> 'TOOLING');
