package tool

import (
	"bytes"
	"context"
	"math"
	"testing"
	"time"

	"github.com/cellargalaxy/geokeep/model"
	"github.com/golang-jwt/jwt"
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

	// 前后端 PBKDF2-HMAC-SHA256 跨端互认向量（与 web/test/utils.test.mjs 共用）
	const crossVector = "pbkdf2_sha256$100000$00112233445566778899aabbccddeeff$1191a22519ee15a6e93c155f1b7eb6128e7229593db74713600fa990089b0164"
	if !VerifyPassword("GeoKeep#2026", crossVector) {
		t.Fatalf("cross-platform PBKDF2 vector verification failed")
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

	// 过期令牌必须拒绝
	expiredClaims := claims
	expiredClaims.ExpiresAt = time.Now().Add(-time.Minute).Unix()
	expiredToken, err := SignJwt(ctx, secret, expiredClaims)
	if err != nil {
		t.Fatalf("SignJwt expired failed: %+v", err)
	}
	if _, err := ParseJwt(ctx, secret, expiredToken); err == nil {
		t.Fatalf("ParseJwt should reject expired token")
	}

	// 非 HS256 签名算法必须拒绝
	hs512Token, err := jwt.NewWithClaims(jwt.SigningMethodHS512, &claims).SignedString([]byte(secret))
	if err != nil {
		t.Fatalf("sign HS512 failed: %+v", err)
	}
	if _, err := ParseJwt(ctx, secret, hs512Token); err == nil {
		t.Fatalf("ParseJwt should reject non-HS256 algorithm")
	}
}

func TestIntrinsicAnomalyAndPolylineSimplification(t *testing.T) {
	badAcc := 10000.1
	okAcc := 10000.0
	cases := []struct {
		name string
		pt   *model.Point
		want bool
	}{
		{"nil point", nil, true},
		{"null island", &model.Point{Latitude: 0, Longitude: 0}, true},
		{"lat above 90", &model.Point{Latitude: 90.5, Longitude: 121.0}, true},
		{"lat below -90", &model.Point{Latitude: -91.0, Longitude: 121.0}, true},
		{"lon above 180", &model.Point{Latitude: 31.0, Longitude: 181.0}, true},
		{"NaN coord", &model.Point{Latitude: math.NaN(), Longitude: 121.0}, true},
		{"Inf coord", &model.Point{Latitude: 31.0, Longitude: math.Inf(1)}, true},
		{"absurd accuracy", &model.Point{Latitude: 31.2, Longitude: 121.4, Accuracy: &badAcc}, true},
		{"valid boundary accuracy", &model.Point{Latitude: 31.2, Longitude: 121.4, Accuracy: &okAcc}, false},
	}
	for _, tc := range cases {
		if got := IsIntrinsicAnomaly(tc.pt); got != tc.want {
			t.Fatalf("%s: IsIntrinsicAnomaly=%v want=%v", tc.name, got, tc.want)
		}
	}

	// 折线抽稀：未超上限保持原样，超出上限压缩至上限以内且保留首尾点
	coords := make([][2]float64, 0, 500)
	for i := 0; i < 500; i++ {
		coords = append(coords, [2]float64{
			121.0 + float64(i)*0.001,
			31.0 + math.Sin(float64(i)*0.2)*0.002,
		})
	}
	rawSegs := [][][2]float64{coords}
	unchanged, didUnchanged := SimplifyMapSegments(rawSegs, 500)
	if didUnchanged || len(unchanged[0]) != 500 {
		t.Fatalf("expected unsimplified polyline when within limit, did=%v len=%d", didUnchanged, len(unchanged[0]))
	}
	simplified, didSimplified := SimplifyMapSegments(rawSegs, 120)
	if !didSimplified || len(simplified[0]) > 120 || len(simplified[0]) < 2 {
		t.Fatalf("expected simplified polyline <= 120 vertices, did=%v len=%d", didSimplified, len(simplified[0]))
	}
	if simplified[0][0] != coords[0] || simplified[0][len(simplified[0])-1] != coords[len(coords)-1] {
		t.Fatalf("simplified polyline must preserve exact start and end coordinates")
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

	// 同秒瞬移 > 1000m（无前序点）
	sameSec := []*model.Point{
		{Id: 20, Timestamp: baseTs, Latitude: 31.2300, Longitude: 121.4700},
		{Id: 21, Timestamp: baseTs, Latitude: 31.2500, Longitude: 121.4700}, // ~2.2km same second
		{Id: 22, Timestamp: baseTs + 60, Latitude: 31.2301, Longitude: 121.4701},
	}
	sameSecFlagged := DetectWindowAnomalies(sameSec)
	if len(sameSecFlagged) != 1 || sameSecFlagged[0] != 21 {
		t.Fatalf("expected same-second teleport id 21 flagged, got=%v", sameSecFlagged)
	}

	// 同秒瞬移（带前序正常点）：必须只标记真正漂移点 25，严禁误杀前序正常点 24
	sameSecWithPrev := []*model.Point{
		{Id: 23, Timestamp: baseTs - 60, Latitude: 31.2300, Longitude: 121.4700},
		{Id: 24, Timestamp: baseTs, Latitude: 31.2301, Longitude: 121.4701},
		{Id: 25, Timestamp: baseTs, Latitude: 31.2800, Longitude: 121.4701}, // ~5.5km spike at same second
		{Id: 26, Timestamp: baseTs + 60, Latitude: 31.2302, Longitude: 121.4702},
	}
	sameSecPrevFlagged := DetectWindowAnomalies(sameSecWithPrev)
	if len(sameSecPrevFlagged) != 1 || sameSecPrevFlagged[0] != 25 {
		t.Fatalf("expected only spike id 25 flagged (not normal id 24), got=%v", sameSecPrevFlagged)
	}

	// 同秒瞬移（漂移点 ID 排在同秒正常点之前）：同样只标记漂移点 28
	sameSecSpikeFirst := []*model.Point{
		{Id: 27, Timestamp: baseTs - 60, Latitude: 31.2300, Longitude: 121.4700},
		{Id: 28, Timestamp: baseTs, Latitude: 31.2800, Longitude: 121.4701}, // spike first
		{Id: 29, Timestamp: baseTs, Latitude: 31.2301, Longitude: 121.4701}, // normal
		{Id: 30, Timestamp: baseTs + 60, Latitude: 31.2302, Longitude: 121.4702},
	}
	sameSecFirstFlagged := DetectWindowAnomalies(sameSecSpikeFirst)
	if len(sameSecFirstFlagged) != 1 || sameSecFirstFlagged[0] != 28 {
		t.Fatalf("expected only spike id 28 flagged, got=%v", sameSecFirstFlagged)
	}

	// 正常高速行车（约 100 km/h）夹杂同秒前后漂移：不误杀行车正常点 41，只标记漂移点 42
	movingCarSameSec := []*model.Point{
		{Id: 40, Timestamp: baseTs - 60, Latitude: 31.0000, Longitude: 121.0000},
		{Id: 41, Timestamp: baseTs, Latitude: 31.0150, Longitude: 121.0000},      // +1.67km in 60s (~100km/h)
		{Id: 42, Timestamp: baseTs, Latitude: 31.0600, Longitude: 121.0000},      // +5km forward same-second spike
		{Id: 43, Timestamp: baseTs + 60, Latitude: 31.0300, Longitude: 121.0000}, // +1.67km in 60s
	}
	movingFlagged := DetectWindowAnomalies(movingCarSameSec)
	if len(movingFlagged) != 1 || movingFlagged[0] != 42 {
		t.Fatalf("expected only moving car spike id 42 flagged, got=%v", movingFlagged)
	}

	// 停留矛盾远跳：前后相距 < 25km，中间跳出 > 50km 且停留 <= 30 分钟
	stayJump := []*model.Point{
		{Id: 50, Timestamp: baseTs, Latitude: 31.2300, Longitude: 121.4700},
		{Id: 51, Timestamp: baseTs + 7200, Latitude: 32.0000, Longitude: 121.4700}, // ~85km away, dwell 0s
		{Id: 52, Timestamp: baseTs + 14400, Latitude: 31.2310, Longitude: 121.4710},
	}
	stayFlagged := DetectWindowAnomalies(stayJump)
	if len(stayFlagged) != 1 || stayFlagged[0] != 51 {
		t.Fatalf("expected stay contradiction id 51 flagged, got=%v", stayFlagged)
	}

	// 相邻异位双漂移点（附带两个正常尾点）：两个漂移点均须检出，且严禁把后续正常点 63 裹进双点窗口误杀
	twoOppositeSpikesWithTwoNormals := []*model.Point{
		{Id: 60, Timestamp: baseTs, Latitude: 31.2300, Longitude: 121.4700},
		{Id: 61, Timestamp: baseTs + 30, Latitude: 31.8000, Longitude: 121.4700},  // ~63km north spike
		{Id: 62, Timestamp: baseTs + 60, Latitude: 30.6000, Longitude: 121.4700},  // ~70km south spike
		{Id: 63, Timestamp: baseTs + 90, Latitude: 31.2300, Longitude: 121.4700},  // normal
		{Id: 64, Timestamp: baseTs + 120, Latitude: 31.2300, Longitude: 121.4700}, // normal
	}
	oppTwoFlagged := DetectWindowAnomalies(twoOppositeSpikesWithTwoNormals)
	if len(oppTwoFlagged) != 2 || oppTwoFlagged[0] != 61 || oppTwoFlagged[1] != 62 {
		t.Fatalf("expected only opposite spikes [61 62] flagged (not normal 63), got=%v", oppTwoFlagged)
	}

	// 相邻异位双漂移点（仅带单个正常尾点）：压缩后必须重扫单点窗口，不得漏判第二个漂移点 72
	twoOppositeSpikesWithOneNormal := []*model.Point{
		{Id: 70, Timestamp: baseTs, Latitude: 31.2300, Longitude: 121.4700},
		{Id: 71, Timestamp: baseTs + 30, Latitude: 31.8000, Longitude: 121.4700}, // spike 1
		{Id: 72, Timestamp: baseTs + 60, Latitude: 30.6000, Longitude: 121.4700}, // spike 2
		{Id: 73, Timestamp: baseTs + 90, Latitude: 31.2300, Longitude: 121.4700}, // normal
	}
	oppOneFlagged := DetectWindowAnomalies(twoOppositeSpikesWithOneNormal)
	if len(oppOneFlagged) != 2 || oppOneFlagged[0] != 71 || oppOneFlagged[1] != 72 {
		t.Fatalf("expected both opposite spikes [71 72] flagged, got=%v", oppOneFlagged)
	}

	// 纯直线双边不可能超速（绕路距离为 0，单靠双边速度 > 2500 km/h 拦截）
	straightHypersonic := []*model.Point{
		{Id: 80, Timestamp: baseTs, Latitude: 30.0, Longitude: 110.0},
		{Id: 81, Timestamp: baseTs + 10, Latitude: 30.0, Longitude: 111.0}, // ~96km in 10s ~= 34600 km/h
		{Id: 82, Timestamp: baseTs + 20, Latitude: 30.0, Longitude: 112.0}, // ~96km in 10s ~= 34600 km/h
	}
	hypersonicFlagged := DetectWindowAnomalies(straightHypersonic)
	if len(hypersonicFlagged) != 1 || hypersonicFlagged[0] != 81 {
		t.Fatalf("expected straight bilateral hypersonic id 81 flagged, got=%v", hypersonicFlagged)
	}
}

func TestDownsampleMapPointsPreservesAnomalies(t *testing.T) {
	points := make([]*model.Point, 0, 500)
	anomalyIds := map[int64]bool{17: true, 123: true, 355: true, 489: true}
	for i := 1; i <= 500; i++ {
		points = append(points, &model.Point{
			Id:        int64(i),
			Timestamp: 1700000000 + int64(i*10),
			Latitude:  31.23 + float64(i)*0.0001,
			Longitude: 121.47,
			Anomaly:   anomalyIds[int64(i)],
		})
	}
	sampled, simplified := DownsampleMapPoints(points, 60)
	if !simplified {
		t.Fatalf("expected simplified=true")
	}
	if len(sampled) != 60 {
		t.Fatalf("expected 60 sampled points, got=%d", len(sampled))
	}
	foundAnomalies := 0
	for i, pt := range sampled {
		if pt.Anomaly {
			foundAnomalies++
		}
		if i > 0 && pt.Timestamp < sampled[i-1].Timestamp {
			t.Fatalf("sampled points out of chronological order at index %d", i)
		}
	}
	if foundAnomalies != len(anomalyIds) {
		t.Fatalf("expected all %d sparse anomalies preserved, got=%d", len(anomalyIds), foundAnomalies)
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
