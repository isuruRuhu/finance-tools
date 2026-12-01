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

// Package config loads settings from environment variables; only secrets and
// environment-specific values must be set.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/oidc"
)

// WSO2 Asgardeo organisation endpoints. Public, the same in every
// environment, so they are defaults rather than required settings.
const (
	DefaultIssuer      = "https://api.asgardeo.io/t/wso2/oauth2/token"
	DefaultJWKSURL     = "https://api.asgardeo.io/t/wso2/oauth2/jwks"
	DefaultUserinfoURL = "https://api.asgardeo.io/t/wso2/oauth2/userinfo"
	DefaultTokenURL    = "https://api.asgardeo.io/t/wso2/oauth2/token"

	// DefaultAccessRequestEmail is used when ACCESS_REQUEST_EMAIL is not set.
	DefaultAccessRequestEmail = "wso2-digital-team@wso2.com"

	// DefaultDashboardCacheTTL is how long a pod keeps the shared dashboard
	// data when DASHBOARD_CACHE_TTL is not set.
	DefaultDashboardCacheTTL = 12 * time.Hour

	// DefaultBudgetsCacheTTL is how long a pod keeps the travel budget
	// summary when BUDGETS_CACHE_TTL is not set.
	DefaultBudgetsCacheTTL = 10 * time.Minute
)

// Config holds all environment-driven settings for the Engagement App Backend.
type Config struct {
	ServerPort string

	JWT JWTConfig

	// EngagementEntityBaseURL is the Engagement Entity's Organization URL on
	// the Choreo gateway. Every entity route except GET /health requires the
	// gateway's JWT assertion from an allowed client application, so calls go
	// through the gateway with the outbound client pair (OUTBOUND_CLIENT_*);
	// a localhost entity (AUTH_DISABLED) is called without a token.
	EngagementEntityBaseURL string

	// Choreo connections; unset, calls to that service answer 503.
	SalesEntityBaseURL string
	HREntityURL        string

	// Client is the one OAuth2 client-credentials pair the backend uses for
	// every outbound WSO2 service (Sales Entity, HR Entity, email), as the
	// legacy Allocations backend does with app_allocation.entity.clientAuthConfig.
	Client OAuthClient

	Email  EmailConfig
	Files  FileConfig
	Travel TravelConfig
	// Currency is the legacy currency conversion service (per diem payments).
	Currency CurrencyConfig

	// CORSAllowedOrigins lists the webapp origins allowed to call this backend
	// from a browser. Empty means none (never a wildcard). Behind the Choreo
	// gateway CORS is the gateway's; locally set http://localhost:3000.
	CORSAllowedOrigins []string

	// ReportMaxConcurrent caps the unpaged report downloads one pod builds at
	// once (REPORT_MAX_CONCURRENT, default 2); each holds a whole report in
	// memory.
	ReportMaxConcurrent int

	// AccessRequestEmail (ACCESS_REQUEST_EMAIL) is where people without
	// Finance-side access are told to write. Defaults to
	// DefaultAccessRequestEmail.
	AccessRequestEmail string

	// DashboardCacheTTL (DASHBOARD_CACHE_TTL, a Go duration such as 1h or 30m;
	// 0 turns the cache off) is how long each pod keeps the dashboard data that
	// is the same for every user. Defaults to DefaultDashboardCacheTTL.
	DashboardCacheTTL time.Duration

	// Budgets is the FY27 Travel Budgets feature (on by default; the Engagement Entity enforces it from its
	// go-live instant, 1 January 2027 unless it is configured otherwise).
	Budgets BudgetConfig
}

// BudgetConfig is the Travel Budgets feature.
type BudgetConfig struct {
	// Enabled (BUDGETS_ENABLED, default TRUE; "false" is the off switch) turns the feature on. Off, the
	// /budgets routes are not registered, budget fields on existing endpoints
	// are ignored and left out, and nothing budget related goes to the entity.
	Enabled bool
	// LineRecipients (BUDGET_LINE_RECIPIENTS, comma separated) get the "needs
	// a budget line" email. Empty sends none.
	LineRecipients []string
	// DocsURL (BUDGET_DOCS_URL, optional, https) is the guide the webapp links to from the budget screens.
	DocsURL string
	// CacheTTL (BUDGETS_CACHE_TTL, default 10m, 0 turns it off) is how long a
	// pod keeps the budget summary and the budget reference data.
	CacheTTL time.Duration
	// ExpenseOptional (BUDGET_EXPENSE_OPTIONAL, default false) accepts a decision when the expense app's
	// processed costs are unavailable. Strict by default: the decision is refused as "figures not ready".
	ExpenseOptional bool
}

// JWTConfig is how the caller's token is verified. There is no switch that
// turns verification off.
type JWTConfig struct {
	// Issuer and JWKSURL verify the Asgardeo access token One WSO2 sends as
	// Authorization: Bearer.
	Issuer  string
	JWKSURL string
	// UserinfoURL is asked for the email and groups an access token omits.
	UserinfoURL string
	// GatewayIssuer and GatewayJWKSURL additionally trust the Choreo
	// gateway's JWT (X-Jwt-Assertion) when it is signed by another issuer.
	// Both or neither.
	GatewayIssuer  string
	GatewayJWKSURL string
	// Audiences is required: the token must contain one of these aud values.
	Audiences []string
	// GatewayAudiences are the aud values accepted on the gateway's JWT.
	// They default to Audiences: the gateway's JWT may name a different
	// audience than the Asgardeo token.
	GatewayAudiences []string
	// ClockSkew is the leeway allowed on exp, nbf and iat.
	ClockSkew time.Duration
}

// OAuthClient is an OAuth2 client-credentials pair.
type OAuthClient struct {
	TokenURL     string
	ClientID     string
	ClientSecret string
	// Scopes are requested in the client-credentials token
	// (OUTBOUND_SCOPES). Empty sends no scope parameter. One token serves
	// every outbound service, so the list must cover every subscribed API
	// that enforces scopes.
	Scopes []string
}

// Configured reports whether the pair is complete.
func (c OAuthClient) Configured() bool { return c.ClientID != "" && c.ClientSecret != "" }

// EmailConfig is the email service and the legacy recipient settings; all optional.
type EmailConfig struct {
	// ServiceURL is required unless Disabled is set.
	ServiceURL string
	// Disabled (EMAIL_DISABLED=true) is the explicit opt-out for local runs:
	// emails are logged and not sent. Without it a missing ServiceURL stops
	// startup, so a deployment typo can't silently stop every email.
	Disabled bool
	// AppBaseURL is the One WSO2 link written into emails.
	AppBaseURL string

	AllocationsFrom string
	TravelFrom      string
	// Live (IS_LIVE_EMAILS, default false) sends emails to their real
	// recipients; set it only in production. Not live, every email goes to
	// TestRecipients alone (legacy isSendTestingEmailsOnlyVal +
	// allocationTestEmail, now for both apps), so staging never mails real people.
	Live bool
	// TestRecipients (EMAIL_TEST_RECIPIENTS) receive every email when not Live.
	TestRecipients []string
	// Suppressed addresses never receive email (noEmailsTo).
	Suppressed []string
	// CCTraveller copies the traveller on travel request emails
	// (isSendEmailToTraveller).
	CCTraveller bool

	AllocationsGroup        string
	PartnerAllocationsGroup string
	// TravelGroup is the Allocations app's travelGroupEmail.
	TravelGroup          string
	InternalApprovers    []string
	MarketingApprovers   []string
	TravelLogisticsGroup string
	FinanceGroup         string
	// CompanyRecipients maps an HR company name to the finance addresses of
	// that subsidiary (companyEmailRecipientsMapping).
	CompanyRecipients map[string][]string
}

// Enabled reports whether emails are sent.
func (e EmailConfig) Enabled() bool { return e.ServiceURL != "" && !e.Disabled }

// CurrencyConfig is the legacy currency conversion service
// ([app_travel.utils] currencyConvertServiceEndpoint, POST /convert-currency).
// Unset URL: adding or editing a per diem payment answers 503.
type CurrencyConfig struct {
	URL string
	// Client is the shared outbound client-credentials pair (OUTBOUND_*).
	Client OAuthClient
}

// Configured reports whether conversions can be made.
func (c CurrencyConfig) Configured() bool { return c.URL != "" && c.Client.Configured() }

// TravelConfig holds legacy Travel data ids that differ per environment.
type TravelConfig struct {
	// VisaNotApplicableID and NoValidVisaID are the visa_status rows the
	// legacy app uses as the "Visa Not Applicable" and "No Valid Visa
	// Available" choices (production 332 and 333; staging 40 and 41).
	VisaNotApplicableID int
	NoValidVisaID       int
}

// FileConfig is the Azure Blob Storage account the legacy Travel app keeps
// visa and travel document images in.
type FileConfig struct {
	// Account unset: uploads and downloads answer 503.
	Account   string
	AccessKey string
}

// Enabled reports whether file storage is configured.
func (f FileConfig) Enabled() bool { return f.Account != "" }

// Load reads configuration from environment variables. Malformed numbers are
// errors, not silently defaulted.
func Load() (*Config, error) {
	skew, err := getSeconds("JWT_CLOCK_SKEW_SECONDS", 60)
	if err != nil {
		return nil, err
	}
	reportMax, err := getPositiveInt("REPORT_MAX_CONCURRENT", 2)
	if err != nil {
		return nil, err
	}
	visaNA, err := getPositiveInt("TRAVEL_VISA_NOT_APPLICABLE_ID", 332)
	if err != nil {
		return nil, err
	}
	noVisa, err := getPositiveInt("TRAVEL_NO_VALID_VISA_ID", 333)
	if err != nil {
		return nil, err
	}
	cacheTTL, err := getDuration("DASHBOARD_CACHE_TTL", DefaultDashboardCacheTTL)
	if err != nil {
		return nil, err
	}
	budgetsTTL, err := getDuration("BUDGETS_CACHE_TTL", DefaultBudgetsCacheTTL)
	if err != nil {
		return nil, err
	}
	budgetsEnabled := true // on by default: "false" is the off switch
	if v := strings.TrimSpace(os.Getenv("BUDGETS_ENABLED")); v != "" {
		if budgetsEnabled, err = strconv.ParseBool(v); err != nil {
			return nil, errors.New("BUDGETS_ENABLED must be true or false")
		}
	}
	expenseOptional := false
	if v := strings.TrimSpace(os.Getenv("BUDGET_EXPENSE_OPTIONAL")); v != "" {
		if expenseOptional, err = strconv.ParseBool(v); err != nil {
			return nil, errors.New("BUDGET_EXPENSE_OPTIONAL must be true or false")
		}
	}
	emailDisabled := false
	if v := strings.TrimSpace(os.Getenv("EMAIL_DISABLED")); v != "" {
		if emailDisabled, err = strconv.ParseBool(v); err != nil {
			return nil, errors.New("EMAIL_DISABLED must be true or false")
		}
	}
	liveEmails := false
	if v := strings.TrimSpace(os.Getenv("IS_LIVE_EMAILS")); v != "" {
		if liveEmails, err = strconv.ParseBool(v); err != nil {
			return nil, errors.New("IS_LIVE_EMAILS must be true or false")
		}
	}
	ccTraveller := false
	if v := strings.TrimSpace(os.Getenv("EMAIL_CC_TRAVELLER")); v != "" {
		if ccTraveller, err = strconv.ParseBool(v); err != nil {
			return nil, errors.New("EMAIL_CC_TRAVELLER must be true or false")
		}
	}
	shared := OAuthClient{
		TokenURL:     getEnvOrDefault("OUTBOUND_TOKEN_URL", DefaultTokenURL),
		ClientID:     strings.TrimSpace(os.Getenv("OUTBOUND_CLIENT_ID")),
		ClientSecret: os.Getenv("OUTBOUND_CLIENT_SECRET"),
		Scopes:       scopeList(os.Getenv("OUTBOUND_SCOPES")),
	}
	currency := CurrencyConfig{URL: trimURL(os.Getenv("CURRENCY_CONVERT_SERVICE_URL")), Client: shared}
	companies := map[string][]string{}
	if raw := strings.TrimSpace(os.Getenv("EMAIL_COMPANY_RECIPIENTS")); raw != "" {
		var m map[string]string
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			return nil, errors.New(`EMAIL_COMPANY_RECIPIENTS must be a JSON object such as {"WSO2 - UK": "a@wso2.com,b@wso2.com"}`)
		}
		for company, list := range m {
			companies[company] = splitList(list)
		}
	}
	audiences := getList("JWT_AUDIENCES")
	gatewayAudiences := getList("GATEWAY_JWT_AUDIENCES")
	if len(gatewayAudiences) == 0 {
		gatewayAudiences = audiences
	}
	return &Config{
		ServerPort: getEnvOrDefault("SERVER_PORT", "8190"),
		JWT: JWTConfig{
			Issuer:           getEnvOrDefault("JWT_ISSUER", DefaultIssuer),
			JWKSURL:          getEnvOrDefault("JWT_JWKS_URL", DefaultJWKSURL),
			UserinfoURL:      getEnvOrDefault("JWT_USERINFO_URL", DefaultUserinfoURL),
			GatewayIssuer:    strings.TrimSpace(os.Getenv("GATEWAY_JWT_ISSUER")),
			GatewayJWKSURL:   strings.TrimSpace(os.Getenv("GATEWAY_JWT_JWKS_URL")),
			Audiences:        audiences,
			GatewayAudiences: gatewayAudiences,
			ClockSkew:        skew,
		},
		EngagementEntityBaseURL: trimURL(os.Getenv("ENGAGEMENT_ENTITY_BASE_URL")),
		SalesEntityBaseURL:      trimURL(os.Getenv("SALES_ENTITY_BASE_URL")),
		HREntityURL:             strings.TrimSpace(os.Getenv("HR_ENTITY_URL")),
		Client:                  shared,
		Email: EmailConfig{
			ServiceURL:              trimURL(os.Getenv("EMAIL_SERVICE_URL")),
			Disabled:                emailDisabled,
			AppBaseURL:              trimURL(getEnvOrDefault("APP_BASE_URL", "https://one.wso2.com")),
			AllocationsFrom:         strings.TrimSpace(os.Getenv("EMAIL_ALLOCATIONS_FROM")),
			TravelFrom:              strings.TrimSpace(os.Getenv("EMAIL_TRAVEL_FROM")),
			Live:                    liveEmails,
			TestRecipients:          getList("EMAIL_TEST_RECIPIENTS"),
			Suppressed:              getList("EMAIL_SUPPRESSED"),
			CCTraveller:             ccTraveller,
			AllocationsGroup:        strings.TrimSpace(os.Getenv("EMAIL_ALLOCATIONS_GROUP")),
			PartnerAllocationsGroup: strings.TrimSpace(os.Getenv("EMAIL_PARTNER_ALLOCATIONS_GROUP")),
			TravelGroup:             strings.TrimSpace(os.Getenv("EMAIL_TRAVEL_GROUP")),
			InternalApprovers:       getList("EMAIL_INTERNAL_APPROVERS"),
			MarketingApprovers:      getList("EMAIL_MARKETING_APPROVERS"),
			TravelLogisticsGroup:    strings.TrimSpace(os.Getenv("EMAIL_TRAVEL_LOGISTICS_GROUP")),
			FinanceGroup:            strings.TrimSpace(os.Getenv("EMAIL_FINANCE_GROUP")),
			CompanyRecipients:       companies,
		},
		Files: FileConfig{
			Account:   strings.TrimSpace(os.Getenv("FILE_STORAGE_ACCOUNT")),
			AccessKey: strings.TrimSpace(os.Getenv("FILE_STORAGE_ACCESS_KEY")),
		},
		Travel:              TravelConfig{VisaNotApplicableID: visaNA, NoValidVisaID: noVisa},
		Currency:            currency,
		CORSAllowedOrigins:  getList("CORS_ALLOWED_ORIGINS"),
		ReportMaxConcurrent: reportMax,
		AccessRequestEmail:  strings.TrimSpace(getEnvOrDefault("ACCESS_REQUEST_EMAIL", DefaultAccessRequestEmail)),
		DashboardCacheTTL:   cacheTTL,
		Budgets: BudgetConfig{Enabled: budgetsEnabled, LineRecipients: getList("BUDGET_LINE_RECIPIENTS"),
			DocsURL:         strings.TrimSpace(os.Getenv("BUDGET_DOCS_URL")),
			CacheTTL:        budgetsTTL,
			ExpenseOptional: expenseOptional},
	}, nil
}

// Validate returns an error naming every setting that is missing or invalid.
func (c *Config) Validate() error {
	var errs []error
	if c.JWT.Issuer == "" {
		errs = append(errs, errors.New("JWT_ISSUER must not be empty"))
	}
	if err := requireHTTPS("JWT_JWKS_URL", c.JWT.JWKSURL); err != nil {
		errs = append(errs, err)
	}
	if err := requireHTTPS("JWT_USERINFO_URL", c.JWT.UserinfoURL); err != nil {
		errs = append(errs, err)
	}
	if (c.JWT.GatewayIssuer == "") != (c.JWT.GatewayJWKSURL == "") {
		errs = append(errs, errors.New("GATEWAY_JWT_ISSUER and GATEWAY_JWT_JWKS_URL are set together"))
	} else if c.JWT.GatewayJWKSURL != "" {
		if err := requireHTTPS("GATEWAY_JWT_JWKS_URL", c.JWT.GatewayJWKSURL); err != nil {
			errs = append(errs, err)
		}
		if c.JWT.GatewayIssuer == c.JWT.Issuer {
			errs = append(errs, errors.New("GATEWAY_JWT_ISSUER must differ from JWT_ISSUER"))
		}
	}
	if len(c.JWT.Audiences) == 0 {
		errs = append(errs, errors.New("JWT_AUDIENCES is required (this application's One WSO2 client id)"))
	}
	if c.EngagementEntityBaseURL == "" {
		errs = append(errs, errors.New("ENGAGEMENT_ENTITY_BASE_URL is required"))
	}
	if c.Email.ServiceURL == "" && !c.Email.Disabled {
		errs = append(errs, errors.New("EMAIL_SERVICE_URL is required (set EMAIL_DISABLED=true to only log emails)"))
	}
	// Not live (the default), emails go only to the test recipients: without
	// any, refuse to start rather than mail real people from staging.
	if c.Email.Enabled() && !c.Email.Live && len(c.Email.TestRecipients) == 0 {
		errs = append(errs, errors.New("EMAIL_TEST_RECIPIENTS is required unless IS_LIVE_EMAILS=true (production only)"))
	}
	for _, r := range c.Email.TestRecipients {
		if !strings.Contains(r, "@") || strings.ContainsAny(r, " \t\r\n<>;") {
			errs = append(errs, fmt.Errorf("EMAIL_TEST_RECIPIENTS: %q is not an email address", r))
		}
	}
	// With EMAIL_DISABLED the email URL is never used, so it needs neither
	// the client pair nor https.
	emailURL := ""
	if c.Email.Enabled() {
		emailURL = c.Email.ServiceURL
	}
	// The Engagement Entity is in another Choreo project, reached through its
	// Organization endpoint with a subscription; only a local one runs open.
	entityURL := ""
	if !isLoopback(c.EngagementEntityBaseURL) {
		entityURL = c.EngagementEntityBaseURL
	}
	needsClient := map[string]string{
		"ENGAGEMENT_ENTITY_BASE_URL":   entityURL,
		"SALES_ENTITY_BASE_URL":        c.SalesEntityBaseURL,
		"HR_ENTITY_URL":                c.HREntityURL,
		"EMAIL_SERVICE_URL":            emailURL,
		"CURRENCY_CONVERT_SERVICE_URL": c.Currency.URL,
	}
	for _, key := range []string{"ENGAGEMENT_ENTITY_BASE_URL", "SALES_ENTITY_BASE_URL", "HR_ENTITY_URL", "EMAIL_SERVICE_URL", "CURRENCY_CONVERT_SERVICE_URL"} {
		if needsClient[key] != "" && !c.Client.Configured() {
			errs = append(errs, fmt.Errorf("OUTBOUND_CLIENT_ID and OUTBOUND_CLIENT_SECRET are required when %s is set", key))
			break
		}
	}
	// These carry the client secret or the bearer tokens it buys, so they
	// must not go out in clear text. Unset ones are optional.
	for _, u := range []struct{ key, val string }{
		{"OUTBOUND_TOKEN_URL", c.Client.TokenURL},
		{"ENGAGEMENT_ENTITY_BASE_URL", c.EngagementEntityBaseURL},
		{"SALES_ENTITY_BASE_URL", c.SalesEntityBaseURL},
		{"HR_ENTITY_URL", c.HREntityURL},
		{"EMAIL_SERVICE_URL", emailURL},
		{"CURRENCY_CONVERT_SERVICE_URL", c.Currency.URL},
	} {
		if u.val == "" {
			continue
		}
		if err := requireHTTPS(u.key, u.val); err != nil {
			errs = append(errs, err)
		}
	}
	for _, r := range c.Budgets.LineRecipients {
		if !strings.Contains(r, "@") || strings.ContainsAny(r, " \t\r\n<>;") {
			errs = append(errs, fmt.Errorf("BUDGET_LINE_RECIPIENTS: %q is not an email address", r))
		}
	}
	if c.Budgets.DocsURL != "" {
		if err := requireHTTPS("BUDGET_DOCS_URL", c.Budgets.DocsURL); err != nil {
			errs = append(errs, err)
		}
	}
	if c.AccessRequestEmail != "" {
		if a, err := mail.ParseAddress(c.AccessRequestEmail); err != nil || a.Address != c.AccessRequestEmail {
			errs = append(errs, errors.New("ACCESS_REQUEST_EMAIL must be a plain email address such as team@wso2.com"))
		}
	}
	if c.Files.Enabled() && c.Files.AccessKey == "" {
		errs = append(errs, errors.New("FILE_STORAGE_ACCESS_KEY is required when FILE_STORAGE_ACCOUNT is set"))
	}
	return errors.Join(errs...)
}

// isLoopback reports whether raw is an http(s) URL to localhost.
func isLoopback(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	h := u.Hostname()
	return h == "localhost" || h == "127.0.0.1" || h == "::1"
}

func requireHTTPS(key, raw string) error {
	if raw == "" {
		return fmt.Errorf("%s must not be empty", key)
	}
	u, err := url.Parse(raw)
	if err != nil || !oidc.SecureOrLoopback(u) {
		return fmt.Errorf("%s must be an https URL (http only on localhost)", key)
	}
	return nil
}

func trimURL(v string) string { return strings.TrimRight(strings.TrimSpace(v), "/") }

func getEnvOrDefault(key, defaultVal string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return defaultVal
}

// getList splits a comma-separated variable, dropping empty entries.
func getList(key string) []string { return splitList(os.Getenv(key)) }

// scopeList splits OAuth scopes on commas and whitespace, trimmed and
// de-duplicated, in the order given.
func scopeList(v string) []string {
	var out []string
	seen := map[string]bool{}
	for _, s := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || unicode.IsSpace(r) }) {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func splitList(v string) []string {
	var out []string
	for _, part := range strings.Split(v, ",") {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func getSeconds(key string, def int) (time.Duration, error) {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return time.Duration(def) * time.Second, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("%s must be a non-negative whole number of seconds", key)
	}
	return time.Duration(n) * time.Second, nil
}

// getDuration reads a Go duration (1h, 30m, 90s); a bare 0 is allowed and
// means off. Negative or unparsable values are errors.
func getDuration(key string, def time.Duration) (time.Duration, error) {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return def, nil
	}
	if v == "0" {
		return 0, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil || d < 0 {
		return 0, fmt.Errorf("%s must be a non-negative duration such as 1h or 30m (0 turns it off)", key)
	}
	return d, nil
}

func getPositiveInt(key string, def int) (int, error) {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("%s must be a positive whole number", key)
	}
	return n, nil
}
