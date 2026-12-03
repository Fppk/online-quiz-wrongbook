# MCP AI 错题辅导与变式导题协同指南 (`SKILL_MCP_TUTOR`)

> 适用工具：OpenCode / Harness / Workbuddy 及任何支持 HTTP + Bearer Auth JSON-RPC 2.0 的外部 MCP 客户端。

## 1. 客户端接入配置

注册并登录学习者账号后，进入 `/stats` 页面点击「生成/重置 MCP 访问令牌」，复制一次性明文令牌并写入客户端配置：

```json
{
  "mcpServers": {
    "quiz-wrong-book": {
      "type": "http",
      "url": "http://127.0.0.1:8080/mcp",
      "headers": {
        "Authorization": "Bearer <你的 64 位十六进制个人或管理员 MCP 令牌>"
      }
    }
  }
}
```

## 2. 暴露工具说明（JSON-RPC 2.0 `tools/call`）

| 工具名 | 权限要求 | 输入参数 | 典型使用场景 |
| --- | --- | --- | --- |
| `list_subjects` | 公开 / 任意令牌 | `{}` | 获取系统科目目录与已上架题量 |
| `get_user_wrong_questions` | 个人令牌（`student` / `admin`） | `{}` | 读取令牌所属用户的 `ACTIVE` 错题，供 AI 互动讲解或整理本地错题集 |
| `get_user_subject_stats` | 个人令牌（`student` / `admin`） | `{}` | 读取令牌所属用户分科目作答次数、正确数与正确率，辅助定位薄弱科目 |
| `import_questions_draft` | **仅限 `admin` 令牌** | `{"questions": [...]}`（≤ 500 题） | 由 AI 举一反三生成变式题单后以 `ARCHIVED` 草稿写入题库，需管理员登录 `/admin` 审核后手动上架 |

## 3. 安全隔离原则
- 服务端收到 `Authorization: Bearer <token>` 后仅计算 SHA-256 摘要并匹配 `users.api_token_hash`，绝不将令牌明文持久化至数据库或日志。
- 学习者个人工具由服务端强行注入令牌对应的 `user_id` 查询视图，无法通过参数越权查询他人错题。
- 普通 `student` 令牌调用 `import_questions_draft` 将被服务端以 `-32003`（权限不足）直接拦截。
