package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cellargalaxy/geokeep/config"
	"github.com/cellargalaxy/geokeep/model"
	"github.com/cellargalaxy/geokeep/rdb"
	"github.com/cellargalaxy/geokeep/tool"
	"github.com/cellargalaxy/go_common/util"
	"github.com/gin-gonic/gin"
)

func setupTestEnv(t *testing.T) (*gin.Engine, model.Config, string, string) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	ctx := context.Background()

	writePass := "WritePass1234"
	readPass := "ReadPass1234"
	writeHash, err := tool.HashPassword(ctx, writePass)
	if err != nil {
		t.Fatalf("HashPassword write failed: %+v", err)
	}
	readHash, err := tool.HashPassword(ctx, readPass)
	if err != nil {
		t.Fatalf("HashPassword read failed: %+v", err)
	}
	cfg := model.Config{
		WriteUser: model.WriteUser{
			Username:     "admin",
			PasswordHash: writeHash,
			ApiKey:       "test-api-key-999",
		},
		ReadUsers: []model.ReadUser{
			{Username: "guest", PasswordHash: readHash},
		},
		JwtSecret:       "test-jwt-secret-key-999",
		JwtExpireHour:   24,
		DbBackupCron:    "0 4 * * *",
		DbBackupLimit:   5,
		LoginFailLimit:  3,
		LoginBanMinute:  5,
		ReportFailLimit: 3,
		ReportBanMinute: 5,
	}
	config.SetConfigForTest(&cfg)
	loginBan.reset()
	reportBan.reset()

	dbPath := filepath.Join(t.TempDir(), "geokeep_test.db")
	if err := rdb.InitWithPath(ctx, dbPath); err != nil {
		t.Fatalf("rdb.InitWithPath failed: %+v", err)
	}
	t.Cleanup(func() {
		_ = rdb.Close(ctx)
		config.SetConfigForTest(nil)
		loginBan.reset()
		reportBan.reset()
	})

	return NewEngine(ctx), cfg, writePass, readPass
}

func loginAndGetCookie(t *testing.T, engine *gin.Engine, username, password string) *http.Cookie {
	t.Helper()
	body, _ := json.Marshal(model.LoginReq{Username: username, Password: password})
	req := httptest.NewRequest(http.MethodPost, config.PathAuthLogin, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("login status=%d body=%s", rec.Code, rec.Body.String())
	}
	for _, cookie := range rec.Result().Cookies() {
		if cookie.Name == config.AuthCookieKey {
			return cookie
		}
	}
	t.Fatalf("login did not set auth cookie, body=%s", rec.Body.String())
	return nil
}

func TestPingAndAuthPermissionsAndStreamingExport(t *testing.T) {
	engine, cfg, writePass, readPass := setupTestEnv(t)

	// 1. 纯内存探活
	pingRec := httptest.NewRecorder()
	engine.ServeHTTP(pingRec, httptest.NewRequest(http.MethodGet, util.PathPing, nil))
	if pingRec.Code != http.StatusOK {
		t.Fatalf("ping failed: code=%d", pingRec.Code)
	}

	// 2. 读写用户登录并批量导入（含正常点与漂移噪点）
	writeCookie := loginAndGetCookie(t, engine, "admin", writePass)
	baseTs := int64(1700000000)
	batchReq := model.PointBatchInsertReq{
		Points: []model.PointInput{
			{Timestamp: baseTs, Latitude: 31.2300, Longitude: 121.4700},
			{Timestamp: baseTs + 60, Latitude: 31.2305, Longitude: 121.4705},
			{Timestamp: baseTs + 120, Latitude: 31.4800, Longitude: 121.7200}, // spike
			{Timestamp: baseTs + 180, Latitude: 31.2310, Longitude: 121.4710},
			{Timestamp: baseTs + 240, Latitude: 31.2315, Longitude: 121.4715},
		},
	}
	batchBody, _ := json.Marshal(batchReq)
	req := httptest.NewRequest(http.MethodPost, config.PathPointBatch, bytes.NewReader(batchBody))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(writeCookie)
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"inserted":5`) || !strings.Contains(rec.Body.String(), `"anomalies":1`) {
		t.Fatalf("unexpected batch insert response: %s", rec.Body.String())
	}

	// 3. 只读用户可查询地图、可流式导出，但禁止批量写入与删除
	readCookie := loginAndGetCookie(t, engine, "guest", readPass)
	for _, path := range []string{config.PathPointBatch, config.PathPointDelete} {
		forbidReq := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{}`))
		forbidReq.Header.Set("Content-Type", "application/json")
		forbidReq.AddCookie(readCookie)
		forbidRec := httptest.NewRecorder()
		engine.ServeHTTP(forbidRec, forbidReq)
		if !strings.Contains(forbidRec.Body.String(), `"code":403`) {
			t.Fatalf("expected 403 for read-only user on %s, got=%s", path, forbidRec.Body.String())
		}
	}

	// 流式 GPX 导出（排除噪点应只含 4 个点）
	expReq := httptest.NewRequest(http.MethodGet, config.PathPointExport+"?format=gpx&include_anomaly=false", nil)
	expReq.AddCookie(readCookie)
	expRec := httptest.NewRecorder()
	engine.ServeHTTP(expRec, expReq)
	if expRec.Code != http.StatusOK {
		t.Fatalf("export gpx failed: code=%d", expRec.Code)
	}
	parsedGpx, err := tool.ParseGpx(expRec.Body)
	if err != nil {
		t.Fatalf("exported gpx invalid: %+v", err)
	}
	if len(parsedGpx) != 4 {
		t.Fatalf("expected 4 normal points in exported GPX, got=%d", len(parsedGpx))
	}

	// 4. 修改配置中的密码哈希后，旧 JWT 必须立即失效
	newHash, _ := tool.HashPassword(context.Background(), "NewAdminPass999")
	cfg.WriteUser.PasswordHash = newHash
	config.SetConfigForTest(&cfg)

	meReq := httptest.NewRequest(http.MethodGet, config.PathAuthMe, nil)
	meReq.AddCookie(writeCookie)
	meRec := httptest.NewRecorder()
	engine.ServeHTTP(meRec, meReq)
	if !strings.Contains(meRec.Body.String(), `"code":401`) {
		t.Fatalf("expected old JWT rejected after password hash change, got=%s", meRec.Body.String())
	}
}

func TestThirdPartyReportsAndBanIsolation(t *testing.T) {
	engine, cfg, _, _ := setupTestEnv(t)

	// 触发网页登录连续失败封禁，不应影响第三方定位上报
	for i := 0; i < cfg.LoginFailLimit; i++ {
		body, _ := json.Marshal(model.LoginReq{Username: "admin", Password: "wrong"})
		req := httptest.NewRequest(http.MethodPost, config.PathAuthLogin, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
	}
	bannedReq := httptest.NewRequest(http.MethodPost, config.PathAuthLogin, strings.NewReader(`{"username":"admin","password":"wrong"}`))
	bannedReq.Header.Set("Content-Type", "application/json")
	bannedRec := httptest.NewRecorder()
	engine.ServeHTTP(bannedRec, bannedReq)
	if !strings.Contains(bannedRec.Body.String(), `"code":429`) {
		t.Fatalf("expected login banned 429, got=%s", bannedRec.Body.String())
	}

	// OwnTracks 上报：返回 []
	otReq := httptest.NewRequest(http.MethodPost, config.PathReportOwntracks+"?api_key="+cfg.WriteUser.ApiKey,
		strings.NewReader(`{"_type":"location","lat":31.23,"lon":121.47,"tst":1700001000,"vel":36,"alt":12,"acc":5}`))
	otReq.Header.Set("Content-Type", "application/json")
	otRec := httptest.NewRecorder()
	engine.ServeHTTP(otRec, otReq)
	if otRec.Code != http.StatusOK || strings.TrimSpace(otRec.Body.String()) != "[]" {
		t.Fatalf("unexpected owntracks resp: code=%d body=%s", otRec.Code, otRec.Body.String())
	}

	// Overland 上报：返回 201 {"result":"ok"}
	olReq := httptest.NewRequest(http.MethodPost, config.PathReportOverland,
		strings.NewReader(`{"locations":[{"type":"Feature","geometry":{"type":"Point","coordinates":[121.48,31.24]},"properties":{"timestamp":"2023-11-14T22:30:00Z","speed":10,"altitude":15,"horizontal_accuracy":8}}]}`))
	olReq.Header.Set("Authorization", "Bearer "+cfg.WriteUser.ApiKey)
	olReq.Header.Set("Content-Type", "application/json")
	olRec := httptest.NewRecorder()
	engine.ServeHTTP(olRec, olReq)
	if olRec.Code != http.StatusCreated || !strings.Contains(olRec.Body.String(), `"result":"ok"`) {
		t.Fatalf("unexpected overland resp: code=%d body=%s", olRec.Code, olRec.Body.String())
	}

	// Traccar 心跳与 OsmAnd 表单上报
	hbReq := httptest.NewRequest(http.MethodPost, config.PathReportTraccar+"?id=phone1&api_key="+cfg.WriteUser.ApiKey, nil)
	hbRec := httptest.NewRecorder()
	engine.ServeHTTP(hbRec, hbReq)
	if hbRec.Code != http.StatusOK || strings.TrimSpace(hbRec.Body.String()) != "[]" {
		t.Fatalf("unexpected traccar heartbeat resp: code=%d body=%s", hbRec.Code, hbRec.Body.String())
	}

	trReq := httptest.NewRequest(http.MethodGet, config.PathReportTraccar+"?id=phone1&lat=31.25&lon=121.49&timestamp=1700002000&speed=10&api_key="+cfg.WriteUser.ApiKey, nil)
	trRec := httptest.NewRecorder()
	engine.ServeHTTP(trRec, trReq)
	if trRec.Code != http.StatusOK || strings.TrimSpace(trRec.Body.String()) != "[]" {
		t.Fatalf("unexpected traccar point resp: code=%d body=%s", trRec.Code, trRec.Body.String())
	}
}
