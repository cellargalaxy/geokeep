package tool

import (
	"bytes"
	"context"
	"math"
	"testing"
	"time"

	"github.com/cellargalaxy/geokeep/model"
)

func TestPasswordHashRoundTrip(t *testing.T) {
	ctx := context.Background()
	encoded, err := HashPassword(ctx, "GeoKeep#2026")
	if err != nil {
		t.Fatalf("HashPassword failed: %+v", err)
	}
	if !IsValidPasswordHash(encoded) {
		t.Fatalf("expected valid password hash, got %q", encoded)
	}
	if !VerifyPassword("GeoKeep#2026", encoded) {
		t.Fatalf("VerifyPassword should succeed for matching password")
	}
	if VerifyPassword("wrong-password", encoded) {
		t.Fatalf("VerifyPassword should fail for wrong password")
	}
	if IsValidPasswordHash("plain-text") {
		t.Fatalf("plain-text must be rejected as password hash")
	}
}

func TestJwtSignParseRoundTrip(t *testing.T) {
	ctx := context.Background()
	secret := "test-jwt-secret-123456"
	claims := model.Claims{
		Username:       "admin",
		Role:           model.RoleWrite,
		PasswordDigest: "abcdef0123456789",
	}
	claims.ExpiresAt = time.Now().Add(time.Hour).Unix()

	tokenStr, err := SignJwt(ctx, secret, claims)
	if err != nil {
		t.Fatalf("SignJwt failed: %+v", err)
	}
	parsed, err := ParseJwt(ctx, secret, tokenStr)
	if err != nil {
		t.Fatalf("ParseJwt failed: %+v", err)
	}
	if parsed.Username != claims.Username || parsed.Role != claims.Role || parsed.PasswordDigest != claims.PasswordDigest {
		t.Fatalf("claims mismatch: got=%+v want=%+v", parsed, claims)
	}
	if _, err := ParseJwt(ctx, "wrong-secret", tokenStr); err == nil {
		t.Fatalf("ParseJwt should reject wrong secret")
	}
}

func TestAnomalyDetectionRules(t *testing.T) {
	baseTs := int64(1700000000)

	// 正常民航客机直线巡航（约 900 km/h）不应被误杀
	flight := make([]*model.Point, 0, 10)
	for i := 0; i < 10; i++ {
		flight = append(flight, &model.Point{
			Id:        int64(i + 1),
			Timestamp: baseTs + int64(i*60),
			Latitude:  30.0,
			Longitude: 110.0 + float64(i)*0.15, // ~14.4 km/min ~= 864 km/h
		})
	}
	if flagged := DetectWindowAnomalies(flight); len(flagged) != 0 {
		t.Fatalf("straight flight must not be flagged, got=%v", flagged)
	}

	// 单点基站折返漂移：跳出 20 km 再跳回（额外绕路 40 km / 120s = 1200 km/h > 300 km/h）
	singleSpike := []*model.Point{
		{Id: 1, Timestamp: baseTs, Latitude: 31.2300, Longitude: 121.4700},
		{Id: 2, Timestamp: baseTs + 60, Latitude: 31.2305, Longitude: 121.4705},
		{Id: 3, Timestamp: baseTs + 120, Latitude: 31.4300, Longitude: 121.6700}, // spike
		{Id: 4, Timestamp: baseTs + 180, Latitude: 31.2310, Longitude: 121.4710},
		{Id: 5, Timestamp: baseTs + 240, Latitude: 31.2315, Longitude: 121.4715},
	}
	flagged := DetectWindowAnomalies(singleSpike)
	if len(flagged) != 1 || flagged[0] != 3 {
		t.Fatalf("expected spike id 3 flagged, got=%v", flagged)
	}

	// 连续 3 点基站漂移（需要回看多点窗口才能包住）
	burstSpike := []*model.Point{
		{Id: 10, Timestamp: baseTs, Latitude: 31.2300, Longitude: 121.4700},
		{Id: 11, Timestamp: baseTs + 30, Latitude: 31.2302, Longitude: 121.4702},
		{Id: 12, Timestamp: baseTs + 60, Latitude: 31.5000, Longitude: 121.8000},
		{Id: 13, Timestamp: baseTs + 90, Latitude: 31.5000, Longitude: 121.8000},
		{Id: 14, Timestamp: baseTs + 120, Latitude: 31.5000, Longitude: 121.8000},
		{Id: 15, Timestamp: baseTs + 150, Latitude: 31.2304, Longitude: 121.4704},
		{Id: 16, Timestamp: baseTs + 180, Latitude: 31.2306, Longitude: 121.4706},
	}
	burstFlagged := DetectWindowAnomalies(burstSpike)
	if len(burstFlagged) != 3 {
		t.Fatalf("expected 3 burst spike ids flagged, got=%v", burstFlagged)
	}

	// 同秒瞬移 > 1000m
	sameSec := []*model.Point{
		{Id: 20, Timestamp: baseTs, Latitude: 31.2300, Longitude: 121.4700},
		{Id: 21, Timestamp: baseTs, Latitude: 31.2500, Longitude: 121.4700}, // ~2.2km same second
		{Id: 22, Timestamp: baseTs + 60, Latitude: 31.2301, Longitude: 121.4701},
	}
	sameSecFlagged := DetectWindowAnomalies(sameSec)
	if len(sameSecFlagged) != 1 || sameSecFlagged[0] != 21 {
		t.Fatalf("expected same-second teleport id 21 flagged, got=%v", sameSecFlagged)
	}

	// 停留矛盾远跳：前后相距 < 25km，中间跳出 > 50km 且停留 <= 30 分钟
	stayJump := []*model.Point{
		{Id: 30, Timestamp: baseTs, Latitude: 31.2300, Longitude: 121.4700},
		{Id: 31, Timestamp: baseTs + 7200, Latitude: 32.0000, Longitude: 121.4700}, // ~85km away, dwell 0s
		{Id: 32, Timestamp: baseTs + 14400, Latitude: 31.2310, Longitude: 121.4710},
	}
	stayFlagged := DetectWindowAnomalies(stayJump)
	if len(stayFlagged) != 1 || stayFlagged[0] != 31 {
		t.Fatalf("expected stay contradiction id 31 flagged, got=%v", stayFlagged)
	}
}

func TestGpxAndGeojsonRoundTrip(t *testing.T) {
	speed := 42.5
	alt := 128.4
	acc := 6.5
	src := []*model.Point{
		{Id: 1, Timestamp: 1700000000, Latitude: 31.2304, Longitude: 121.4737, Speed: &speed, Altitude: &alt, Accuracy: &acc},
		{Id: 2, Timestamp: 1700000060, Latitude: 31.2350, Longitude: 121.4800, Altitude: &alt},
	}

	var gpxBuf bytes.Buffer
	gw := NewGpxStreamWriter(&gpxBuf)
	if err := gw.WriteHeader(); err != nil {
		t.Fatalf("gpx header failed: %+v", err)
	}
	for _, pt := range src {
		if err := gw.WritePoint(pt); err != nil {
			t.Fatalf("gpx write point failed: %+v", err)
		}
	}
	if err := gw.WriteFooter(); err != nil {
		t.Fatalf("gpx footer failed: %+v", err)
	}

	gpxParsed, err := ParseGpx(&gpxBuf)
	if err != nil {
		t.Fatalf("ParseGpx failed: %+v", err)
	}
	if len(gpxParsed) != len(src) {
		t.Fatalf("gpx round-trip count mismatch: got=%d want=%d", len(gpxParsed), len(src))
	}
	if gpxParsed[0].Timestamp != src[0].Timestamp || math.Abs(gpxParsed[0].Latitude-src[0].Latitude) > 1e-6 || gpxParsed[0].Speed == nil || *gpxParsed[0].Speed != speed {
		t.Fatalf("gpx point[0] mismatch: got=%+v want=%+v", gpxParsed[0], src[0])
	}

	var geoBuf bytes.Buffer
	jw := NewGeojsonStreamWriter(&geoBuf)
	if err := jw.WriteHeader(); err != nil {
		t.Fatalf("geojson header failed: %+v", err)
	}
	for _, pt := range src {
		if err := jw.WritePoint(pt); err != nil {
			t.Fatalf("geojson write point failed: %+v", err)
		}
	}
	if err := jw.WriteFooter(); err != nil {
		t.Fatalf("geojson footer failed: %+v", err)
	}

	geoParsed, err := ParseGeojson(&geoBuf)
	if err != nil {
		t.Fatalf("ParseGeojson failed: %+v", err)
	}
	if len(geoParsed) != len(src) {
		t.Fatalf("geojson round-trip count mismatch: got=%d want=%d", len(geoParsed), len(src))
	}
	if geoParsed[0].Timestamp != src[0].Timestamp || math.Abs(geoParsed[0].Longitude-src[0].Longitude) > 1e-6 || geoParsed[0].Accuracy == nil || *geoParsed[0].Accuracy != acc {
		t.Fatalf("geojson point[0] mismatch: got=%+v want=%+v", geoParsed[0], src[0])
	}
}
