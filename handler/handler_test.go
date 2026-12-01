package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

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

	// 1.5 超大登录请求体必须被请求体上限拦截
	oversizedBody := fmt.Sprintf(`{"username":"admin","password":"%s"}`, strings.Repeat("a", maxLoginBodyBytes+1024))
	oversizedReq := httptest.NewRequest(http.MethodPost, config.PathAuthLogin, strings.NewReader(oversizedBody))
	oversizedReq.Header.Set("Content-Type", "application/json")
	oversizedRec := httptest.NewRecorder()
	engine.ServeHTTP(oversizedRec, oversizedReq)
	if !strings.Contains(oversizedRec.Body.String(), `"code":400`) {
		t.Fatalf("expected 400 for oversized login body, got=%s", oversizedRec.Body.String())
	}

	// 2. 读写用户登录，校验 /api/auth/me 正常返回读写身份并批量导入（含正常点与漂移噪点）
	writeCookie := loginAndGetCookie(t, engine, "admin", writePass)
	writeMeReq := httptest.NewRequest(http.MethodGet, config.PathAuthMe, nil)
	writeMeReq.AddCookie(writeCookie)
	writeMeRec := httptest.NewRecorder()
	engine.ServeHTTP(writeMeRec, writeMeReq)
	var writeMeEnv struct {
		Code int            `json:"code"`
		Data model.UserInfo `json:"data"`
	}
	if err := json.Unmarshal(writeMeRec.Body.Bytes(), &writeMeEnv); err != nil || writeMeEnv.Code != 200 ||
		writeMeEnv.Data.Username != "admin" || writeMeEnv.Data.Role != model.RoleWrite || !writeMeEnv.Data.CanWrite {
		t.Fatalf("unexpected write user /api/auth/me response: %s", writeMeRec.Body.String())
	}

	// 同步校验 Authorization Bearer 令牌方式可正常通过 /api/auth/me
	bearerMeReq := httptest.NewRequest(http.MethodGet, config.PathAuthMe, nil)
	bearerMeReq.Header.Set("Authorization", "Bearer "+writeCookie.Value)
	bearerMeRec := httptest.NewRecorder()
	engine.ServeHTTP(bearerMeRec, bearerMeReq)
	if !strings.Contains(bearerMeRec.Body.String(), `"code":200`) || !strings.Contains(bearerMeRec.Body.String(), `"username":"admin"`) {
		t.Fatalf("unexpected bearer /api/auth/me response: %s", bearerMeRec.Body.String())
	}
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

	// 3. 只读用户可查询当前身份与地图、可流式导出，但禁止批量写入与删除
	readCookie := loginAndGetCookie(t, engine, "guest", readPass)
	readMeReq := httptest.NewRequest(http.MethodGet, config.PathAuthMe, nil)
	readMeReq.AddCookie(readCookie)
	readMeRec := httptest.NewRecorder()
	engine.ServeHTTP(readMeRec, readMeReq)
	var readMeEnv struct {
		Code int            `json:"code"`
		Data model.UserInfo `json:"data"`
	}
	if err := json.Unmarshal(readMeRec.Body.Bytes(), &readMeEnv); err != nil || readMeEnv.Code != 200 ||
		readMeEnv.Data.Username != "guest" || readMeEnv.Data.Role != model.RoleRead || readMeEnv.Data.CanWrite {
		t.Fatalf("unexpected read-only user /api/auth/me response: %s", readMeRec.Body.String())
	}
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

	// Traccar JSON 上报（coords.speed 单位 m/s -> km/h）与负值速度转空值校验
	trJsonReq := httptest.NewRequest(http.MethodPost, config.PathReportTraccar,
		strings.NewReader(`{"location":{"timestamp":1700002100,"coords":{"latitude":31.26,"longitude":121.50,"speed":10}}}`))
	trJsonReq.Header.Set("X-API-Key", cfg.WriteUser.ApiKey)
	trJsonReq.Header.Set("Content-Type", "application/json")
	trJsonRec := httptest.NewRecorder()
	engine.ServeHTTP(trJsonRec, trJsonReq)
	if trJsonRec.Code != http.StatusOK {
		t.Fatalf("unexpected traccar json resp: code=%d body=%s", trJsonRec.Code, trJsonRec.Body.String())
	}

	negSpeedReq := httptest.NewRequest(http.MethodPost, config.PathReportOwntracks,
		strings.NewReader(`{"_type":"location","lat":31.27,"lon":121.51,"tst":1700002200,"vel":-1}`))
	negSpeedReq.Header.Set("X-API-Key", cfg.WriteUser.ApiKey)
	negSpeedRec := httptest.NewRecorder()
	engine.ServeHTTP(negSpeedRec, negSpeedReq)
	if negSpeedRec.Code != http.StatusOK {
		t.Fatalf("unexpected owntracks negative speed resp: code=%d body=%s", negSpeedRec.Code, negSpeedRec.Body.String())
	}

	// 查库断言三类协议的速度单位换算结果（OwnTracks km/h、Overland m/s->km/h、Traccar 表单 knots->km/h、Traccar JSON m/s->km/h、负值转 nil）
	stored, total, err := rdb.SelectPoints(context.Background(), model.PointInquiry{
		IncludeAnomaly: true,
		Sort:           model.SortTimestampAsc,
		Page:           1,
		PageSize:       20,
	})
	if err != nil || total != 5 {
		t.Fatalf("select reported points failed: total=%d err=%+v", total, err)
	}
	type ptKey struct {
		ts  int64
		lat float64
	}
	byKey := make(map[ptKey]*model.Point, len(stored))
	for _, pt := range stored {
		byKey[ptKey{ts: pt.Timestamp, lat: pt.Latitude}] = pt
	}
	assertSpeed := func(ts int64, lat, want float64, label string) {
		pt := byKey[ptKey{ts: ts, lat: lat}]
		if pt == nil || pt.Speed == nil || math.Abs(*pt.Speed-want) > 1e-6 {
			t.Fatalf("%s speed mismatch at ts=%d lat=%.2f: got=%v want=%.2f", label, ts, lat, pt, want)
		}
	}
	assertSpeed(1700001000, 31.23, 36.0, "OwnTracks km/h")
	assertSpeed(1700001000, 31.24, 36.0, "Overland m/s->km/h")
	assertSpeed(1700002000, 31.25, 18.52, "Traccar OsmAnd knots->km/h")
	assertSpeed(1700002100, 31.26, 36.0, "Traccar JSON m/s->km/h")
	if pt := byKey[ptKey{ts: 1700002200, lat: 31.27}]; pt == nil || pt.Speed != nil {
		t.Fatalf("negative speed must be stored as nil, got=%+v", pt)
	}
}

func TestRateBanExpiryResetAndConcurrency(t *testing.T) {
	const (
		limit    = 3
		duration = 5 * time.Minute
	)
	ban := new(rateBan)
	now := time.Now()

	for i := 1; i < limit; i++ {
		if got := ban.fail(now, duration); got != i {
			t.Fatalf("fail count mismatch: got=%d want=%d", got, i)
		}
		if ban.check(now, limit) {
			t.Fatalf("should not ban before reaching limit at count=%d", i)
		}
	}
	if got := ban.fail(now, duration); got != limit {
		t.Fatalf("fail count mismatch at limit: got=%d want=%d", got, limit)
	}
	if !ban.check(now.Add(duration-time.Second), limit) {
		t.Fatalf("should remain banned before expiry")
	}

	// 到期自动解封，且解封后的首次失败重新从 1 计数，不应立刻再触发封禁
	afterExpiry := now.Add(duration)
	if ban.check(afterExpiry, limit) {
		t.Fatalf("should unban after expiry")
	}
	if got := ban.fail(afterExpiry, duration); got != 1 {
		t.Fatalf("expected count reset to 1 after expiry, got=%d", got)
	}
	if ban.check(afterExpiry, limit) {
		t.Fatalf("first failure after expiry must not immediately re-ban")
	}

	// 并发失败累加不丢计数
	concurrentBan := new(rateBan)
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			concurrentBan.fail(now, duration)
		}()
	}
	wg.Wait()
	if concurrentBan.count != 20 {
		t.Fatalf("concurrent fail count mismatch: got=%d want=20", concurrentBan.count)
	}
}

func TestPointsEndpointsRealtimeDelayedCatchAndLogout(t *testing.T) {
	engine, cfg, writePass, _ := setupTestEnv(t)
	writeCookie := loginAndGetCookie(t, engine, "admin", writePass)

	// 1. 实时单点上报延迟收网：P1 -> P2 -> Spike -> P3，P3 到达后补标 Spike 为异常
	otPoints := []string{
		`{"_type":"location","lat":31.2300,"lon":121.4700,"tst":1700000000}`,
		`{"_type":"location","lat":31.2305,"lon":121.4705,"tst":1700000060}`,
		`{"_type":"location","lat":31.5800,"lon":121.8200,"tst":1700000120}`, // spike
		`{"_type":"location","lat":31.2310,"lon":121.4710,"tst":1700000180}`,
		`{"_type":"transition","lat":31.9999,"lon":121.9999,"tst":1700000200}`, // non-location ignored
	}
	for _, payload := range otPoints {
		req := httptest.NewRequest(http.MethodPost, config.PathReportOwntracks, strings.NewReader(payload))
		req.Header.Set("Authorization", "Bearer "+cfg.WriteUser.ApiKey)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("owntracks upload failed: code=%d body=%s", rec.Code, rec.Body.String())
		}
	}

	// 2. 地图查询接口验证分段与统计（含异常点共 4 点，正常 3 点，异常 1 点）
	mapReq := httptest.NewRequest(http.MethodPost, config.PathPointMap,
		strings.NewReader(`{"start_time":1699999900,"end_time":1700001000,"include_anomaly":true}`))
	mapReq.Header.Set("Content-Type", "application/json")
	mapReq.AddCookie(writeCookie)
	mapRec := httptest.NewRecorder()
	engine.ServeHTTP(mapRec, mapReq)
	var mapEnv struct {
		Code int                `json:"code"`
		Data model.PointMapResp `json:"data"`
	}
	if err := json.Unmarshal(mapRec.Body.Bytes(), &mapEnv); err != nil || mapEnv.Code != 200 {
		t.Fatalf("query map failed: %s", mapRec.Body.String())
	}
	if mapEnv.Data.Stats.PointCount != 4 || mapEnv.Data.Stats.NormalCount != 3 || mapEnv.Data.Stats.AnomalyCount != 1 {
		t.Fatalf("unexpected map stats: %+v", mapEnv.Data.Stats)
	}
	if len(mapEnv.Data.Segments) != 1 || len(mapEnv.Data.Segments[0]) != 3 {
		t.Fatalf("expected 1 normal segment with 3 vertices, got=%+v", mapEnv.Data.Segments)
	}

	// 3. 表格分页查询接口与排序校验
	selReq := httptest.NewRequest(http.MethodPost, config.PathPointSelect,
		strings.NewReader(`{"include_anomaly":true,"sort":"timestamp asc","page":1,"page_size":2}`))
	selReq.Header.Set("Content-Type", "application/json")
	selReq.AddCookie(writeCookie)
	selRec := httptest.NewRecorder()
	engine.ServeHTTP(selRec, selReq)
	var selEnv struct {
		Code int                   `json:"code"`
		Data model.PointSelectResp `json:"data"`
	}
	if err := json.Unmarshal(selRec.Body.Bytes(), &selEnv); err != nil || selEnv.Code != 200 {
		t.Fatalf("select points failed: %s", selRec.Body.String())
	}
	if selEnv.Data.Total != 4 || len(selEnv.Data.List) != 2 {
		t.Fatalf("unexpected select resp: total=%d len=%d", selEnv.Data.Total, len(selEnv.Data.List))
	}

	// 4. 日历高亮接口（UTC+8 归日为 2023-11-15）与非法月份拦截
	calReq := httptest.NewRequest(http.MethodPost, config.PathPointCalendar,
		strings.NewReader(`{"year":2023,"month":11,"tz_offset_min":480,"include_anomaly":false}`))
	calReq.Header.Set("Content-Type", "application/json")
	calReq.AddCookie(writeCookie)
	calRec := httptest.NewRecorder()
	engine.ServeHTTP(calRec, calReq)
	if !strings.Contains(calRec.Body.String(), `"2023-11-15"`) {
		t.Fatalf("expected 2023-11-15 in calendar resp: %s", calRec.Body.String())
	}

	badCalReq := httptest.NewRequest(http.MethodPost, config.PathPointCalendar,
		strings.NewReader(`{"year":2023,"month":13,"tz_offset_min":480}`))
	badCalReq.Header.Set("Content-Type", "application/json")
	badCalReq.AddCookie(writeCookie)
	badCalRec := httptest.NewRecorder()
	engine.ServeHTTP(badCalRec, badCalReq)
	if strings.Contains(badCalRec.Body.String(), `"code":200`) {
		t.Fatalf("expected invalid month rejected, got=%s", badCalRec.Body.String())
	}

	// 5. GeoJSON 流式导出往返校验 + 非法时间范围前置拦截返回 400（不写出半截文件）
	geoReq := httptest.NewRequest(http.MethodGet, config.PathPointExport+"?format=geojson&include_anomaly=false", nil)
	geoReq.AddCookie(writeCookie)
	geoRec := httptest.NewRecorder()
	engine.ServeHTTP(geoRec, geoReq)
	if geoRec.Code != http.StatusOK {
		t.Fatalf("geojson export failed: code=%d", geoRec.Code)
	}
	geoParsed, err := tool.ParseGeojson(geoRec.Body)
	if err != nil || len(geoParsed) != 3 {
		t.Fatalf("exported geojson mismatch: len=%d err=%+v", len(geoParsed), err)
	}

	badExpReq := httptest.NewRequest(http.MethodGet, config.PathPointExport+"?format=gpx&start_time=2000&end_time=1000", nil)
	badExpReq.AddCookie(writeCookie)
	badExpRec := httptest.NewRecorder()
	engine.ServeHTTP(badExpRec, badExpReq)
	if badExpRec.Code != http.StatusBadRequest || strings.Contains(badExpRec.Body.String(), "<gpx") {
		t.Fatalf("expected 400 JSON without GPX header for invalid export range, got code=%d body=%s", badExpRec.Code, badExpRec.Body.String())
	}

	// 6. 重复导入固有异常点（0,0）不应虚高统计异常数
	dupZeroBody := `{"points":[{"timestamp":1700000500,"latitude":0,"longitude":0}]}`
	firstZero := httptest.NewRequest(http.MethodPost, config.PathPointBatch, strings.NewReader(dupZeroBody))
	firstZero.Header.Set("Content-Type", "application/json")
	firstZero.AddCookie(writeCookie)
	firstZeroRec := httptest.NewRecorder()
	engine.ServeHTTP(firstZeroRec, firstZero)
	if !strings.Contains(firstZeroRec.Body.String(), `"inserted":1`) || !strings.Contains(firstZeroRec.Body.String(), `"anomalies":1`) {
		t.Fatalf("expected first zero-point anomalies=1, got=%s", firstZeroRec.Body.String())
	}

	secondZero := httptest.NewRequest(http.MethodPost, config.PathPointBatch, strings.NewReader(dupZeroBody))
	secondZero.Header.Set("Content-Type", "application/json")
	secondZero.AddCookie(writeCookie)
	secondZeroRec := httptest.NewRecorder()
	engine.ServeHTTP(secondZeroRec, secondZero)
	if !strings.Contains(secondZeroRec.Body.String(), `"inserted":0`) || !strings.Contains(secondZeroRec.Body.String(), `"anomalies":0`) {
		t.Fatalf("expected duplicate zero-point anomalies=0, got=%s", secondZeroRec.Body.String())
	}

	// 7. 读写用户真实批量删除
	delBody := fmt.Sprintf(`{"ids":[%d]}`, selEnv.Data.List[0].Id)
	delReq := httptest.NewRequest(http.MethodPost, config.PathPointDelete, strings.NewReader(delBody))
	delReq.Header.Set("Content-Type", "application/json")
	delReq.AddCookie(writeCookie)
	delRec := httptest.NewRecorder()
	engine.ServeHTTP(delRec, delReq)
	if !strings.Contains(delRec.Body.String(), `"deleted":1`) {
		t.Fatalf("expected deleted=1, got=%s", delRec.Body.String())
	}

	// 8. 退出登录清理 Cookie
	logoutReq := httptest.NewRequest(http.MethodPost, config.PathAuthLogout, nil)
	logoutRec := httptest.NewRecorder()
	engine.ServeHTTP(logoutRec, logoutReq)
	cleared := false
	for _, cookie := range logoutRec.Result().Cookies() {
		if cookie.Name == config.AuthCookieKey && cookie.MaxAge < 0 {
			cleared = true
		}
	}
	if !cleared {
		t.Fatalf("expected logout to clear auth cookie")
	}
}

func TestThirdPartyProtocolsEdgeCasesRedactionAndReportBan(t *testing.T) {
	engine, cfg, writePass, _ := setupTestEnv(t)

	// 1. 请求日志 URI 脱敏校验
	redacted := redactRequestURI("/api/v1/traccar/points?id=p1&api_key=secret123&token=tok456&lat=31.2")
	if strings.Contains(redacted, "secret123") || strings.Contains(redacted, "tok456") || !strings.Contains(redacted, "lat=31.2") {
		t.Fatalf("unexpected redacted uri: %s", redacted)
	}

	// 2. OwnTracks / Overland 非法 JSON 返回 400 而非 500
	badOt := httptest.NewRequest(http.MethodPost, config.PathReportOwntracks, strings.NewReader(`{bad json`))
	badOt.Header.Set("X-API-Key", cfg.WriteUser.ApiKey)
	badOtRec := httptest.NewRecorder()
	engine.ServeHTTP(badOtRec, badOt)
	if badOtRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for malformed OwnTracks JSON, got=%d", badOtRec.Code)
	}

	badOl := httptest.NewRequest(http.MethodPost, config.PathReportOverland, strings.NewReader(`{bad json`))
	badOl.Header.Set("X-API-Key", cfg.WriteUser.ApiKey)
	badOlRec := httptest.NewRecorder()
	engine.ServeHTTP(badOlRec, badOl)
	if badOlRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for malformed Overland JSON, got=%d", badOlRec.Code)
	}

	// Traccar 带 id 网址参数时，畸形 JSON 必须返回 400、无效坐标 JSON 必须返回 422，严禁回落误判为心跳 200 导致丢点
	badTrJson := httptest.NewRequest(http.MethodPost, config.PathReportTraccar+"?id=dev1", strings.NewReader(`{"location":`))
	badTrJson.Header.Set("X-API-Key", cfg.WriteUser.ApiKey)
	badTrJson.Header.Set("Content-Type", "application/json")
	badTrJsonRec := httptest.NewRecorder()
	engine.ServeHTTP(badTrJsonRec, badTrJson)
	if badTrJsonRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for malformed Traccar JSON with id param, got=%d body=%s", badTrJsonRec.Code, badTrJsonRec.Body.String())
	}

	invalidTrJson := httptest.NewRequest(http.MethodPost, config.PathReportTraccar+"?id=dev1", strings.NewReader(`{"location":{"coords":{"latitude":"bad"}}}`))
	invalidTrJson.Header.Set("X-API-Key", cfg.WriteUser.ApiKey)
	invalidTrJson.Header.Set("Content-Type", "application/json")
	invalidTrJsonRec := httptest.NewRecorder()
	engine.ServeHTTP(invalidTrJsonRec, invalidTrJson)
	if invalidTrJsonRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 for unparseable Traccar JSON with id param, got=%d body=%s", invalidTrJsonRec.Code, invalidTrJsonRec.Body.String())
	}

	trJsonHb := httptest.NewRequest(http.MethodPost, config.PathReportTraccar, strings.NewReader(`{"id":"dev1","battery":85}`))
	trJsonHb.Header.Set("X-API-Key", cfg.WriteUser.ApiKey)
	trJsonHb.Header.Set("Content-Type", "application/json")
	trJsonHbRec := httptest.NewRecorder()
	engine.ServeHTTP(trJsonHbRec, trJsonHb)
	if trJsonHbRec.Code != http.StatusOK || strings.TrimSpace(trJsonHbRec.Body.String()) != "[]" {
		t.Fatalf("expected 200 [] for valid Traccar JSON heartbeat, got=%d body=%s", trJsonHbRec.Code, trJsonHbRec.Body.String())
	}

	// 3. Overland 历史停留补报过滤（departure_date 为过去年份时跳过，4001 年保留）
	visitPayload := `{"locations":[
		{"type":"Feature","geometry":{"type":"Point","coordinates":[121.40,31.20]},"properties":{"timestamp":"2023-11-15T01:00:00Z","action":"visit","departure_date":"2023-11-15T00:30:00Z"}},
		{"type":"Feature","geometry":{"type":"Point","coordinates":[121.41,31.21]},"properties":{"timestamp":"2023-11-15T01:05:00Z","action":"visit","departure_date":"4001-01-01T00:00:00Z"}}
	]}`
	olVisit := httptest.NewRequest(http.MethodPost, config.PathReportOverland, strings.NewReader(visitPayload))
	olVisit.Header.Set("Authorization", "Bearer "+cfg.WriteUser.ApiKey)
	olVisitRec := httptest.NewRecorder()
	engine.ServeHTTP(olVisitRec, olVisit)
	if olVisitRec.Code != http.StatusCreated {
		t.Fatalf("overland visit payload failed: code=%d body=%s", olVisitRec.Code, olVisitRec.Body.String())
	}

	// 4. Traccar 多格式兼容：JSON location.coords + 表单 POST + latitude/lng 别名
	trJson := httptest.NewRequest(http.MethodPost, config.PathReportTraccar,
		strings.NewReader(`{"location":{"timestamp":"2023-11-15T02:00:00Z","coords":{"latitude":31.22,"longitude":121.42,"speed":10,"altitude":20,"accuracy":5}}}`))
	trJson.Header.Set("X-API-Key", cfg.WriteUser.ApiKey)
	trJson.Header.Set("Content-Type", "application/json")
	trJsonRec := httptest.NewRecorder()
	engine.ServeHTTP(trJsonRec, trJson)
	if trJsonRec.Code != http.StatusOK {
		t.Fatalf("traccar json failed: code=%d body=%s", trJsonRec.Code, trJsonRec.Body.String())
	}

	trForm := httptest.NewRequest(http.MethodPost, config.PathReportTraccar,
		strings.NewReader("id=dev1&latitude=31.23&lng=121.43&timestamp=1700014000"))
	trForm.Header.Set("X-API-Key", cfg.WriteUser.ApiKey)
	trForm.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	trFormRec := httptest.NewRecorder()
	engine.ServeHTTP(trFormRec, trForm)
	if trFormRec.Code != http.StatusOK {
		t.Fatalf("traccar form failed: code=%d body=%s", trFormRec.Code, trFormRec.Body.String())
	}

	// 5. Overland 单次上报超过 10000 点自动分批成功（不卡死手机队列）
	var sb strings.Builder
	sb.WriteString(`{"locations":[`)
	for i := 0; i < 10100; i++ {
		if i > 0 {
			sb.WriteByte(',')
		}
		fmt.Fprintf(&sb, `{"type":"Feature","geometry":{"type":"Point","coordinates":[%.6f,%.6f]},"properties":{"timestamp":%d}}`,
			121.50+float64(i)*0.00001, 31.30, 1700100000+i*5)
	}
	sb.WriteString(`]}`)
	bigOl := httptest.NewRequest(http.MethodPost, config.PathReportOverland, strings.NewReader(sb.String()))
	bigOl.Header.Set("X-API-Key", cfg.WriteUser.ApiKey)
	bigOlRec := httptest.NewRecorder()
	engine.ServeHTTP(bigOlRec, bigOl)
	if bigOlRec.Code != http.StatusCreated {
		t.Fatalf("overland >10000 points chunked ingest failed: code=%d body=%s", bigOlRec.Code, bigOlRec.Body.String())
	}

	// 验证落库总数：1 (未离开visit) + 2 (traccar) + 10100 (overland) = 10103
	writeCookie := loginAndGetCookie(t, engine, "admin", writePass)
	selReq := httptest.NewRequest(http.MethodPost, config.PathPointSelect, strings.NewReader(`{"include_anomaly":true,"page":1,"page_size":10}`))
	selReq.Header.Set("Content-Type", "application/json")
	selReq.AddCookie(writeCookie)
	selRec := httptest.NewRecorder()
	engine.ServeHTTP(selRec, selReq)
	var selEnv struct {
		Code int                   `json:"code"`
		Data model.PointSelectResp `json:"data"`
	}
	if err := json.Unmarshal(selRec.Body.Bytes(), &selEnv); err != nil || selEnv.Data.Total != 10103 {
		t.Fatalf("expected total=10103 (historical visit filtered), got=%d body=%s", selEnv.Data.Total, selRec.Body.String())
	}

	// 验证查询与删除接口请求体体积上限拦截
	bigMapBody := fmt.Sprintf(`{"start_time":0,"end_time":0,"pad":"%s"}`, strings.Repeat("a", maxQueryBodyBytes+1024))
	bigMapReq := httptest.NewRequest(http.MethodPost, config.PathPointMap, strings.NewReader(bigMapBody))
	bigMapReq.Header.Set("Content-Type", "application/json")
	bigMapReq.AddCookie(writeCookie)
	bigMapRec := httptest.NewRecorder()
	engine.ServeHTTP(bigMapRec, bigMapReq)
	if strings.Contains(bigMapRec.Body.String(), `"code":200`) {
		t.Fatalf("expected oversized map query body rejected, got=%s", bigMapRec.Body.String())
	}

	bigDelBody := fmt.Sprintf(`{"ids":[1],"pad":"%s"}`, strings.Repeat("a", maxDeleteBodyBytes+1024))
	bigDelReq := httptest.NewRequest(http.MethodPost, config.PathPointDelete, strings.NewReader(bigDelBody))
	bigDelReq.Header.Set("Content-Type", "application/json")
	bigDelReq.AddCookie(writeCookie)
	bigDelRec := httptest.NewRecorder()
	engine.ServeHTTP(bigDelRec, bigDelReq)
	if strings.Contains(bigDelRec.Body.String(), `"code":200`) {
		t.Fatalf("expected oversized delete body rejected, got=%s", bigDelRec.Body.String())
	}

	// 6. 上报密钥连续失败触发独立限流 429
	for i := 0; i < cfg.ReportFailLimit; i++ {
		badKeyReq := httptest.NewRequest(http.MethodPost, config.PathReportOwntracks, strings.NewReader(`{}`))
		badKeyReq.Header.Set("X-API-Key", "wrong-key")
		badKeyRec := httptest.NewRecorder()
		engine.ServeHTTP(badKeyRec, badKeyReq)
		if badKeyRec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 before report ban, got=%d", badKeyRec.Code)
		}
	}
	bannedRep := httptest.NewRequest(http.MethodPost, config.PathReportOwntracks, strings.NewReader(`{}`))
	bannedRep.Header.Set("X-API-Key", cfg.WriteUser.ApiKey)
	bannedRepRec := httptest.NewRecorder()
	engine.ServeHTTP(bannedRepRec, bannedRep)
	if bannedRepRec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 after report ban limit, got=%d", bannedRepRec.Code)
	}
}
