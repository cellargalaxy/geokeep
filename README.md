# GeoKeep

轻量自托管个人位置历史记录与轨迹回放服务。

## 技术栈

- 后端：Go、Gin、GORM、SQLite（预写日志模式）、内置定时任务调度器
- 前端：Vue 3、Vite、TypeScript、MapLibre GL JS（编译产物内嵌进单一 Go 可执行文件）

## 本地构建与运行

```bash
cd web && npm install && npm run build && cd ..
go build -o geokeep .
./geokeep
```

首次启动时会自动生成 `resource/geokeep.yaml` 并在启动日志中打印一次初始用户名、随机密码与上报访问密钥。默认监听 `:7675`（可通过环境变量 `LISTEN_ADDR` 调整）。

## 第三方定位应用上报接口

使用配置文件中读写用户的 `api_key` 鉴权（优先推荐 `Authorization: Bearer`、`X-API-Key` 请求头或 OwnTracks 基础认证密码位，也兼容请求参数 `api_key` / `token`）：

- OwnTracks：`POST /api/v1/owntracks/points`
- Overland：`POST /api/v1/overland/batches`
- Traccar：`POST /api/v1/traccar/points` 或 `GET /api/v1/traccar/points`
