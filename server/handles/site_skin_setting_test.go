package handles

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/OpenListTeam/OpenList/v4/internal/bootstrap/data"
	"github.com/OpenListTeam/OpenList/v4/internal/conf"
	"github.com/OpenListTeam/OpenList/v4/internal/db"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/internal/op"
	"github.com/OpenListTeam/OpenList/v4/server/common"
	"github.com/OpenListTeam/OpenList/v4/server/middlewares"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

type apiResp struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

func setupSiteSkinTest(t *testing.T) (*gin.Engine, string, string) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	database, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	oldConf, oldDir, oldSecret := conf.Conf, conf.DataDir, common.SecretKey
	conf.Conf = conf.DefaultConfig(t.TempDir())
	conf.DataDir = t.TempDir()
	common.SecretKey = []byte("site-skin-test-secret")
	db.Init(database)
	op.SettingCacheUpdate()
	t.Cleanup(func() {
		conf.Conf, conf.DataDir, common.SecretKey = oldConf, oldDir, oldSecret
		op.SettingCacheUpdate()
	})

	// Seed initial global settings including site_skin.
	var initial []model.SettingItem
	for i, item := range data.InitialSettings() {
		if item.Key == conf.SiteSkin || item.Key == conf.Token || item.Key == conf.SiteTitle {
			item.Index = uint(i)
			initial = append(initial, item)
		}
	}
	if err := db.SaveSettingItems(initial); err != nil {
		t.Fatalf("seed settings: %v", err)
	}
	op.SettingCacheUpdate()

	guest := &model.User{Username: "guest", Role: model.GUEST, BasePath: "/", Disabled: false}
	guest.SetPassword("guest-pass")
	if err := db.CreateUser(guest); err != nil {
		t.Fatalf("create guest: %v", err)
	}
	normal := &model.User{Username: "alice", Role: model.GENERAL, BasePath: "/"}
	normal.SetPassword("alice-pass")
	if err := db.CreateUser(normal); err != nil {
		t.Fatalf("create normal user: %v", err)
	}
	admin := &model.User{Username: "admin", Role: model.ADMIN, BasePath: "/"}
	admin.SetPassword("admin-pass")
	if err := db.CreateUser(admin); err != nil {
		t.Fatalf("create admin: %v", err)
	}

	normalToken, err := common.GenerateToken(normal)
	if err != nil {
		t.Fatalf("normal token: %v", err)
	}
	adminToken, err := common.GenerateToken(admin)
	if err != nil {
		t.Fatalf("admin token: %v", err)
	}

	r := gin.New()
	r.ContextWithFallback = true
	api := r.Group("/api")
	api.GET("/public/settings", PublicSettings)
	adminGroup := api.Group("/admin/setting", middlewares.Auth(false), middlewares.AuthAdmin)
	adminGroup.GET("/list", ListSettings)
	adminGroup.POST("/save", SaveSettings)
	adminGroup.POST("/default", DefaultSettings)

	return r, normalToken, adminToken
}

func doJSON(t *testing.T, r *gin.Engine, method, path, token string, body any) apiResp {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", token)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	var resp apiResp
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode %s %s response %q: %v", method, path, w.Body.String(), err)
	}
	return resp
}

func TestSiteSkinSettingAuthValidationAndPersistence(t *testing.T) {
	r, normalToken, adminToken := setupSiteSkinTest(t)

	// 1. Public settings expose site_skin=default without authentication.
	pub := doJSON(t, r, http.MethodGet, "/api/public/settings", "", nil)
	if pub.Code != 200 {
		t.Fatalf("public settings code=%d msg=%s", pub.Code, pub.Message)
	}
	var pubMap map[string]string
	if err := json.Unmarshal(pub.Data, &pubMap); err != nil {
		t.Fatal(err)
	}
	if pubMap[conf.SiteSkin] != "default" {
		t.Fatalf("expected default site_skin, got %q", pubMap[conf.SiteSkin])
	}

	// 2. Guest (unauthenticated) and normal user cannot modify site_skin.
	payload := []model.SettingItem{{Key: conf.SiteSkin, Value: "ledger"}}
	if resp := doJSON(t, r, http.MethodPost, "/api/admin/setting/save", "", payload); resp.Code != 403 {
		t.Fatalf("guest save expected 403, got %d (%s)", resp.Code, resp.Message)
	}
	if resp := doJSON(t, r, http.MethodPost, "/api/admin/setting/save", normalToken, payload); resp.Code != 403 {
		t.Fatalf("normal user save expected 403, got %d (%s)", resp.Code, resp.Message)
	}
	if got := op.GetPublicSettingsMap()[conf.SiteSkin]; got != "default" {
		t.Fatalf("non-admin save mutated site_skin to %q", got)
	}

	// 3. Admin submitting invalid skin values is rejected with 400 and does not mutate DB.
	for _, invalid := range []string{"", "unknown", "classic", "../ledger", "LEDGER"} {
		resp := doJSON(t, r, http.MethodPost, "/api/admin/setting/save", adminToken, []model.SettingItem{
			{Key: conf.SiteSkin, Value: invalid},
		})
		if resp.Code != 400 {
			t.Fatalf("invalid value %q expected 400, got %d (%s)", invalid, resp.Code, resp.Message)
		}
	}
	if got := op.GetPublicSettingsMap()[conf.SiteSkin]; got != "default" {
		t.Fatalf("invalid admin save mutated site_skin to %q", got)
	}

	// 4. Real admin can save site_skin=ledger; even with a partial payload, group/flag/options stay intact.
	saveResp := doJSON(t, r, http.MethodPost, "/api/admin/setting/save", adminToken, []model.SettingItem{
		{Key: conf.SiteSkin, Value: " ledger ", Group: model.SITE, Flag: model.PRIVATE},
	})
	if saveResp.Code != 200 {
		t.Fatalf("admin save failed: %d %s", saveResp.Code, saveResp.Message)
	}

	// Public settings reflect ledger immediately and after clearing cache (simulating reload/other browsers).
	pubAfter := doJSON(t, r, http.MethodGet, "/api/public/settings", "", nil)
	if err := json.Unmarshal(pubAfter.Data, &pubMap); err != nil {
		t.Fatal(err)
	}
	if pubMap[conf.SiteSkin] != "ledger" {
		t.Fatalf("expected ledger after save, got %q", pubMap[conf.SiteSkin])
	}

	op.SettingCacheUpdate()
	stored, err := db.GetSettingItemByKey(conf.SiteSkin)
	if err != nil {
		t.Fatalf("db read site_skin: %v", err)
	}
	if stored.Value != "ledger" || stored.Group != model.GLOBAL || stored.Flag != model.PUBLIC || stored.Type != conf.TypeSelect || stored.Options != "default,ledger" {
		t.Fatalf("unexpected persisted site_skin metadata: %+v", stored)
	}

	// 5. Global settings list and default reset both include site_skin.
	listResp := doJSON(t, r, http.MethodGet, "/api/admin/setting/list?group=4", adminToken, nil)
	if listResp.Code != 200 {
		t.Fatalf("list global settings failed: %d %s", listResp.Code, listResp.Message)
	}
	var globalItems []model.SettingItem
	if err := json.Unmarshal(listResp.Data, &globalItems); err != nil {
		t.Fatal(err)
	}
	foundGlobal := false
	for _, it := range globalItems {
		if it.Key == conf.SiteSkin {
			foundGlobal = true
			if it.Value != "ledger" {
				t.Fatalf("expected ledger in global list, got %q", it.Value)
			}
		}
	}
	if !foundGlobal {
		t.Fatal("site_skin missing from global setting group")
	}

	defResp := doJSON(t, r, http.MethodPost, "/api/admin/setting/default?group=4", adminToken, nil)
	if defResp.Code != 200 {
		t.Fatalf("default global settings failed: %d %s", defResp.Code, defResp.Message)
	}
	var defItems []model.SettingItem
	if err := json.Unmarshal(defResp.Data, &defItems); err != nil {
		t.Fatal(err)
	}
	foundDefault := false
	for _, it := range defItems {
		if it.Key == conf.SiteSkin {
			foundDefault = true
			if it.Value != "default" || it.Options != "default,ledger" || it.Flag != model.PUBLIC {
				t.Fatalf("unexpected default site_skin item: %+v", it)
			}
		}
	}
	if !foundDefault {
		t.Fatal("site_skin missing from default global settings")
	}
}
