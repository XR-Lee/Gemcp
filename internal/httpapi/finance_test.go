package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	"github.com/XR-Lee/Gemcp/ent/enttest"
	"github.com/XR-Lee/Gemcp/internal/auth"
	"github.com/XR-Lee/Gemcp/internal/finance"
	"github.com/XR-Lee/Gemcp/internal/secrets"
	"github.com/gin-gonic/gin"
	_ "github.com/mattn/go-sqlite3"
)

func TestFinanceHTTPContract(t *testing.T) {
	gin.SetMode(gin.TestMode)
	client := enttest.Open(t, dialect.SQLite, "file:"+t.Name()+"?mode=memory&cache=shared&_fk=1")
	defer client.Close()
	ctx := context.Background()
	tenant, err := client.Tenant.Create().SetName("Finance HTTP").Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	project, err := client.Project.Create().SetTenantID(tenant.ID).SetName("Research").SetSlug("research").
		SetMonthlyBudgetMilli(100_000).SetMaxExperimentMilli(50_000).SetTimezone("UTC").Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	service := finance.NewService(client, finance.WithClock(func() time.Time {
		return time.Date(2026, 7, 22, 12, 0, 0, 0, time.UTC)
	}))
	handlers := NewFinanceHandlers(service)
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(principalContextKey, authenticatedContext{Principal: auth.Principal{
			TenantID: tenant.ID, UserPublicID: "owner-1", Role: "owner",
		}})
		c.Next()
	})
	router.GET("/finance", handlers.Dashboard)
	router.POST("/projects/:id/budget-adjustments", handlers.Adjust)

	body := `{"direction":"credit","amount_milli":25000,"reason":"Initial AutoDL test credit","idempotency_key":"finance-http-001"}`
	request := httptest.NewRequest(http.MethodPost, "/projects/"+project.PublicID.String()+"/budget-adjustments", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != http.StatusCreated || !strings.Contains(response.Body.String(), `"direction":"credit"`) {
		t.Fatalf("create status=%d body=%s", response.Code, response.Body.String())
	}

	request = httptest.NewRequest(http.MethodPost, "/projects/"+project.PublicID.String()+"/budget-adjustments", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	response = httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"idempotent":true`) {
		t.Fatalf("repeat status=%d body=%s", response.Code, response.Body.String())
	}

	request = httptest.NewRequest(http.MethodGet, "/finance?period=2026-07&project_id="+project.PublicID.String(), nil)
	response = httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"credits_milli":25000`) || !strings.Contains(response.Body.String(), `"available_milli":125000`) {
		t.Fatalf("dashboard status=%d body=%s", response.Code, response.Body.String())
	}

	request = httptest.NewRequest(http.MethodGet, "/finance?period=bad", nil)
	response = httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("invalid period status=%d body=%s", response.Code, response.Body.String())
	}
}

func BenchmarkFinanceDashboardHTTP(b *testing.B) {
	ctx := b.Context()
	client := enttest.Open(b, dialect.SQLite, "file:"+b.Name()+"?mode=memory&cache=shared&_fk=1")
	defer client.Close()
	tenant := client.Tenant.Create().SetName("Finance benchmark").SaveX(ctx)
	project := client.Project.Create().SetTenantID(tenant.ID).SetName("Bench").SetSlug("bench").
		SetMonthlyBudgetMilli(100_000).SetMaxExperimentMilli(10_000).SetTimezone("America/Los_Angeles").SaveX(ctx)
	start := time.Date(2026, 7, 2, 1, 0, 0, 0, time.UTC)
	const rows = 1000
	for i := range rows {
		client.BudgetEntry.Create().SetTenantID(tenant.ID).SetProjectID(project.ID).
			SetKind("adjustment").SetPeriod("2026-07").SetAmountMilli(-1).
			SetDescription("test credit").SetCreatedAt(start.Add(time.Duration(i) * time.Minute)).ExecX(ctx)
	}

	// Authenticate once during setup. Every measured GET validates the session.
	password := "dashboard benchmark"
	hash, err := auth.HashPassword(password)
	if err != nil {
		b.Fatal(err)
	}
	user := client.User.Create().SetTenantID(tenant.ID).SetEmail("bench@example.invalid").SetPasswordHash(hash).SaveX(ctx)
	key, err := secrets.GenerateMasterKey()
	if err != nil {
		b.Fatal(err)
	}
	box, err := secrets.New(key)
	if err != nil {
		b.Fatal(err)
	}
	sessions := auth.NewService(client, box, time.Hour)
	login, err := sessions.Login(ctx, user.Email, password)
	if err != nil {
		b.Fatal(err)
	}
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(NewAuthHandlers(sessions, true).RequireSession())
	router.GET("/api/v1/finance", NewFinanceHandlers(finance.NewService(client)).Dashboard)
	cookie := &http.Cookie{Name: sessionCookieName, Value: login.SessionToken}
	var response *httptest.ResponseRecorder
	for b.Loop() {
		request := httptest.NewRequest(http.MethodGet, "/api/v1/finance?period=2026-07", nil)
		request.AddCookie(cookie)
		response = httptest.NewRecorder()
		router.ServeHTTP(response, request)
		if response.Code != http.StatusOK {
			b.Fatalf("dashboard status %d", response.Code)
		}
	}
	var body struct{ Data finance.Dashboard }
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		b.Fatal(err)
	}
	got := body.Data
	if got.Totals.CreditsMilli != rows || len(got.Ledger) != 200 || len(got.Daily) != 2 ||
		got.Daily[0].Date != "2026-07-01" || got.Daily[0].CreditsMilli != 360 ||
		got.Daily[1].Date != "2026-07-02" || got.Daily[1].CreditsMilli != 640 {
		b.Fatal("dashboard totals, local dates or ledger page changed")
	}
}
