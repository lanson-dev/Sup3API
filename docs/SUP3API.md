# Sup3API 客户门户与 API 契约

客户页面使用 Sup3API；`/admin/*` 保留 Sub2API 管理界面。API 层负责认证、协议适配、模型路由、异步任务、用量与资产交付。游戏编辑器、场景和应用业务不进入网关。

## 页面与维护入口

| 页面 | 实现 |
| --- | --- |
| `/home` | `Sup3APIHomeView.vue`；样式 `sup3api-landing.css`，交互三维视觉 `LandingMesh.vue` |
| `/keys` | `frontend/src/views/user/KeysView.vue` |
| `/sup3api.html`、`/agraphs.html` | 重定向到 `/home`，不维护第二套首页 |
| `/connect` | `frontend/src/views/sup3api/ConnectView.vue` |
| `/docs/:section?` | `DocsView.vue`；内容与示例在 `frontend/src/content/sup3api.ts` |
| `/dashboard`、`/usage` | 复用 `views/user/DashboardView.vue`、`UsageView.vue` 完整统计功能，沿用 Sup3API 客户外壳 |
| 登录、注册、找回密码等 | 复用认证逻辑，使用 Sup3API `AuthLayout` |
| 其他用户页面 | Sup3API `AppLayout` 分支；管理员路由沿用原布局 |
| `/docs/assets.openapi.json` | 从 `docs/sup3/openapi.json` 同步的可下载 3D Schema |

全站图标使用 `frontend/public/sup3api-mark.svg` 的白底三角网格标记。客户界面的站名与图标独立于管理员配置。原始上游图标保存在 `assets/upstream/sub2api-logo.svg`。

## 输入协议

- GPT Responses：`POST /v1/responses`，`input_text` / `input_image` 内容块。
- Chat Completions：`POST /v1/chat/completions`，`messages` 与 `image_url.url`。
- Claude：`POST /v1/messages`，`content`、`image.source`、`max_tokens`。
- GPT Images：`POST /v1/images/generations` 与 `/v1/images/edits`；编辑使用 multipart。
- 3D：`POST /v1/assets/jobs` 与不生成模型的 `/v1/assets/quotes`。

LLM/图像采用现有网关路由，实际支持取决于密钥分组、供应商账号类型与模型。没有因为增加前端而宣称所有官方端点都已代理。

统一 3D 请求保持 `provider / operation / model / inputs / parameters / provider_options`。新增供应商字段封套：

```json
{
  "provider": "meshy",
  "operation": "image_to_3d",
  "input_format": "meshy",
  "payload": {
    "ai_model": "meshy-7.1",
    "image_url": "https://example.com/reference.png",
    "should_texture": true,
    "enable_pbr": true,
    "target_formats": ["glb", "fbx", "obj"]
  }
}
```

这不是透明的原生端点代理。封套在 HTTP 边界规范化后，复用报价、校验、幂等性和所有权检查。未映射字段直接拒绝。Meshy 原生 `mode=preview` 只生成预览，不自动付费精修；统一请求的 `texture=true` 才运行 preview + refine。跨账号的供应商 task ID/file token 不接受；任务引用必须为当前 Key 拥有的 Sup3API job ID。

Meshy 图像新增 PNG/JPEG Base64 data URI 输入，解码后每张最多 10 MiB，最大边长 16384，JSON 总体最多 16 MiB。Tripo 仍要求公开 HTTPS 图像链接。3D 文件使用 `model_url`；没有通用二进制模型上传接口。格式与尺寸还受上游限制。

## 返回契约

GPT/Claude 保留各协议完整的结构化输出、工具调用、用量与流事件。客户端不能只读取一个文本字段。

3D 保留所有已发现的文件，在 `artifacts[]` 暴露带认证、大小、SHA-256 的下载；GLB 解析产生几何、材质、贴图、骨骼、权重、动画组件。组件可能为 absent/unsupported，不伪造缺失结果。

新增 `steps[].provider_result` 保存每阶段供应商完整任务查询 JSON，保留模型特有字段与原始输出。它可能含有会过期的供应商 CDN URL；耐久交付仍使用网关 artifact URL。既有终态任务需 `refresh-artifacts` 才会补充最新阶段的原始返回，历史 preview 原始返回不能凭空补回。

Meshy `parameters.formats` 可选 glb/fbx/obj/stl/usdz/3mf；默认 glb/fbx。无 GLB 时便携组件提取不可用。Tripo 输出取决于操作与模型。

## 测试与构建

```sh
python tools/sync-sup3api-docs.py
cd frontend
corepack pnpm@9.15.9 install --frozen-lockfile
node node_modules/vue-tsc/bin/vue-tsc.js -b
node node_modules/vitest/vitest.mjs run src/content/__tests__/sup3api.spec.ts
node node_modules/vite/bin/vite.js build
cd ../backend
go test ./internal/sup3
go build -tags embed -o sup3api ./cmd/server
```

`tools/sync-sup3api-docs.py --check` 检查站内下载与规范是否一致。完整前端构建由上游 Dockerfile 执行；避免使用上游二进制更新器覆盖此分支。

网页连接诊断仅调用本站同源 GET 或报价 POST；不会自动创建付费任务。API Key 不写入浏览器存储、URL 或代码示例。接入页生成的代码在用户自己的服务端执行。

官方资料链接、兼容范围与费用边界均列于站内 `/docs/sources`、`/docs/native` 和 `/docs/lifecycle`。

统一请求可省略 `input_format` 或填写 `sup3api`；早期 `agraphs` 值仍作为兼容别名接受。对外能力发现返回 `sup3api`。客户端示例环境变量使用 `SUP3API_BASE_URL` / `SUP3API_API_KEY`；服务端凭据在管理员「账号管理」配置，不再从 `SUP3_TRIPO_API_KEY` / `SUP3_MESHY_API_KEY` 环境变量读取。

[站点测试指南](TESTING.md) 包含浏览器验收、无生成费用的检查脚本和手工生成流程。

## Unified output and native compatibility

New requests support `output.formats`, `output.required_components` and validated `extensions.<provider>`. Operation capabilities describe format conditions and extension schemas. Existing field envelopes remain supported. Native `/providers/meshy` and `/providers/tripo/v3` endpoints preserve covered provider workflows and response bodies, with scoped task ownership and optional durable idempotency. Native tasks/files are separate from unified jobs/delivery and use provider credits. No upload, lists, webhooks or historical task import. See [compatibility contract](COMPATIBILITY.md) and on-site `/docs/compatibility` / `/docs/output`.

## 上游账号与应用密钥

管理员在「账号管理」添加 Tripo/Meshy API Key 账号，支持编辑、停用和余额连接测试。应用从「API 密钥」创建 Sup3API Key，按已开通权限调用统一、Tripo 原生或 Meshy 原生接口。上游只支持官方地址直连，不使用 OAuth、Studio 会员额度或代理。用户开通仍使用 `SUP3_ALLOWED_USER_IDS`。

新任务按账号优先级数值、ID 升序选择。钱包模式下首选账号并发已满时，可用同组映射到同一上游模型的空闲账号。任务及后续阶段绑定原账号和凭据版本。已提交的统一任务即使账号额度耗尽也能轮询和刷新结果，发起新消费仍受限。停用、删除或替换凭据会阻止后续上游调用。缺少账号绑定的旧任务需人工核对。

管理端同步用于发现上游候选版本。统一 API 用 `backend/internal/sup3/model_catalog.go` 定义已验证的模型、操作和积分规则，按 Key 的分组、账号映射与白名单过滤。客户端按 `models_by_operation` 读取公开名称，报价响应中的 `resolved_model` 是实际版本。新发现的版本不会自动获得定价或开放生成。

## 3D 钱包计费

默认 `SUP3_BILLING_MODE=provider_native_credits`，不扣用户钱包。切换前确认供应商授权、销售价格和成本，先在测试环境验证。

1. 使用标准运行模式，为用户和同组账号配置启用的余额分组，平台可为 Tripo、Meshy 或混合分组。暂不支持订阅分组。
2. 在分组或关联渠道中按实际的上游模型 ID 配置 **按次计费**（`per_request`）的 USD 单价。没有独立版本的操作使用 `meshy/rig`、`meshy/animate`、`tripo/animate`。有与操作名完全相同的档位时优先采用该档位，例如 `text_to_3d`，否则使用默认按次价。缺价、非正价或不支持的计费方式会拒绝报价和创建。
3. 每个统一任务收一次单价，应用现有用户或分组倍率，保留至多 8 位小数。Meshy 的 preview 和 refine 合并为一次。配置价格时应覆盖纹理、分辨率等选项可能产生的供应商成本。
4. 在部署环境设置 `SUP3_BILLING_MODE=wallet` 并重启。先从 `/connect` 查询能力和报价。此模式拒绝直接向原生端点 POST 生成任务，原生字段可通过统一接口支持的 `input_format` 与 `payload` 传入。恢复默认模式不改变已创建任务的计费快照。保留资产模块运行以完成历史任务结算。

| `billing.status` | 钱包行为 |
| --- | --- |
| `estimate` | 仅报价，`reserved` 是估算值，不锁价、不冻结 |
| `held` | 同一事务创建任务并冻结 `reserved`，计入用户和账号的 3D 并发及 Key 预算 |
| `settled` | 生成成功时实扣 `charged` 并写入共享用量记录。文件交付或输出校验失败不自动退款 |
| `refunded` | 已确认失败、取消或提交前过期，退回 `refunded` |
| `review` | 提交结果不明、查询无法确认或已提交任务超过 24 小时，保持冻结等待对账 |

相同用户、Key 和幂等键以相同请求重试可取回任务。查询、下载、交付重试和刷新不重复收费。已冻结的金额计入 Key 总预算和 5 小时、1 天、7 天的金额窗口。LLM 请求仍按实际用量事后结算，准入检查不能保证并行请求的最终费用不超限。

### 管理员对账

以下路径使用站点管理员鉴权和审计，金额为 USD。

- `GET /api/v1/admin/assets/billing/review` 列出最早的 100 条待核实任务。先向供应商确认提交和扣费结果，避免重复生成。
- `POST /api/v1/admin/assets/billing/review/{job_id}` 使用现有二次验证，提交 `{"charge_usd":0,"reason":"供应商确认未创建任务"}`。允许金额从零到原冻结额，余款退回。同一管理员用相同金额和理由重试不会重复结算。此操作只处理资金，不会修改生成状态或补发文件。
- `GET /api/v1/admin/assets/billing/report?from=2026-12-01T00:00:00Z&to=2026-12-08T00:00:00Z` 按任务创建时间分供应商汇总。默认最近 30 天，RFC3339 时间范围左闭右开，最长 366 天。

报表的供应商成本按完整回报的积分、创建时每积分 USD 成本和账号倍率计算。Tripo 的 `SUP3_TRIPO_CREDIT_USD` 默认 0.01，Meshy 的 `SUP3_MESHY_CREDIT_USD` 默认为空。请按实际合同设置。任一已结算或已退款任务缺少成本时，相关汇总的 `cost_usd` 和 `margin_usd` 为 null，`unknown_costs` 给出缺失数量。成本参数不会改变客户售价。
