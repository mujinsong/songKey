# songKey · 图外键

**Application-Level Graph Foreign Key & SQL Path Navigator**

[![Go](https://img.shields.io/badge/Go-1.23-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![Hertz](https://img.shields.io/badge/CloudWeGo-Hertz%20v0.9.5-5B6CF9)](https://www.cloudwego.io/)
[![Neo4j](https://img.shields.io/badge/Neo4j-5-018BFF?logo=neo4j&logoColor=white)](https://neo4j.com/)
[![MySQL](https://img.shields.io/badge/MySQL-8.0-4479A1?logo=mysql&logoColor=white)](https://www.mysql.com/)
[![Docker](https://img.shields.io/badge/Docker-Compose-2496ED?logo=docker&logoColor=white)](https://www.docker.com/)

> In real-world production environments, database-level foreign keys are often avoided due to lock contention and cascade storms.  
> **songKey** provides foreign-key semantics at the **application layer** by modeling table columns and their relationships in a graph database (Neo4j), enforcing composite in-degree (`degree`) constraints, visualizing cross-table paths, and generating ready-to-use SQL `JOIN` queries.

> 在实际生产环境中，数据库外键容易引发级联锁表与级联风暴，通常不被推荐使用。  
> **songKey** 在应用层以图数据库管理不同表字段间的逻辑关联与复合入度（`degree`）约束，帮助未捋清表关系的新人与不想反复翻查表结构的老手快速梳理关联路径、一键生成可直接执行的 SQL `JOIN` 语句，为日常 CRUD 赋能。

---

## 目录

- [效果预览与直观示例](#效果预览与直观示例)
- [核心特性](#核心特性)
- [系统架构与图建模原理](#系统架构与图建模原理)
- [项目目录结构](#项目目录结构)
- [快速启动](#快速启动)
- [环境变量说明](#环境变量说明)
- [API 参考与实战示例](#api-参考与实战示例)
- [AI Agent 集成（MCP Server 与 Agent Skill）](#ai-agent-集成mcp-server-与-agent-skill)
- [Web 控制台使用指南](#web-控制台使用指南)
- [运行测试与校验](#运行测试与校验)

---

## 效果预览与直观示例

表字段关系示例（Neo4j / 图谱视图）：  
![表关系示例](https://github.com/mujinsong/songKey/assets/44770623/b04cc911-eeef-4378-8a9c-f7f923e59aa0)

查询从某一表的字段如何关联到达另一表的字段：  
![路径查询示例](https://github.com/mujinsong/songKey/assets/44770623/324c6c9a-b3e5-4aec-a467-97a8c542b0c5)

### 内置示例场景输出

项目内置 `memory` 演示模式预置了 7 张电商业务表（`users`、`orders`、`order_items`、`products`、`categories`、`roles`、`user_roles`，共 26 个字段节点与 39 条关系）：

1. **跨 5 表自动生成 SQL JOIN**（`users.id` → `categories.name`）：
   ```sql
   SELECT `t4`.`name`
   FROM `users` AS `t0`
   LEFT JOIN `orders` AS `t1` ON `t0`.`id` = `t1`.`user_id`
   LEFT JOIN `order_items` AS `t2` ON `t1`.`id` = `t2`.`order_id`
   LEFT JOIN `products` AS `t3` ON `t2`.`product_id` = `t3`.`id`
   LEFT JOIN `categories` AS `t4` ON `t3`.`category_id` = `t4`.`id`
   WHERE `t0`.`id` = ?;
   ```

2. **复合主键入度（`degree = 2`）约束演示**（`user_roles(user_id, role_id)` → `user_roles.granted_at`）：
   - 仅传入单起点 `["users.id"]`：`user_roles.granted_at` 仅获得入度 `1 < 2`，路径被固定点算法裁剪，返回 **0** 条可达路径；
   - 同时传入双起点 `["users.id", "roles.id"]`：满足 `degree = 2`，返回 **2** 条收敛路径并自动生成 3 表关联 SQL：
     ```sql
     SELECT `t1`.`granted_at`
     FROM `users` AS `t0`
     LEFT JOIN `user_roles` AS `t1` ON `t0`.`id` = `t1`.`user_id`
     LEFT JOIN `roles` AS `t2` ON `t2`.`id` = `t1`.`role_id`
     WHERE `t0`.`id` = ? AND `t2`.`id` = ?;
     ```

---

## 核心特性

- **字段级图谱建模 & 复合入度（`degree`）**：以表名为节点 `Label`、字段名为节点 `name`，支持唯一性标记（`unique`）与复合到达条件（`degree >= 2`）。
- **最短路径优先（BFS）+ 固定点入度裁剪**：
  - `memory` 模式采用 BFS 逐层搜索，`neo4j` 模式在纯 Cypher 中按 `ORDER BY length(path) ASC` 优先返回最短简单路径（无 APOC 依赖、无笛卡尔积）；
  - 服务端执行迭代固定点裁剪算法（`FilterPathsByDegree`），处理多层级联入度失效。
- **自动生成可执行 SQL JOIN**：
  - 自动剔除冗长绕路，采用最小覆盖路径集生成顶层综合 SQL（`LEFT JOIN` / `INNER JOIN`），同时为每条候选路径生成独立 SQL；
  - 自动跳过同表 `SAME_TABLE` 边、合并同表对多条件为 `ON a AND b`、为自连接分配不同别名（`t0`, `t1`）。
- **MySQL 元数据一键幂等同步**：
  - 通过参数化 `information_schema` 查询拉取表结构、字段与声明外键；
  - 自动识别复合主键（不为复合主键单个字段误标 `unique`，自动推断非主键字段 `degree = 主键列数`，且不在复合主键列之间互连以防绕过入度约束）；
  - 支持 `infer_relations` 按 `*_id` 命名约定推断逻辑外键，并保留已有的更高自定义 `degree`。
- **双存储后端 & 图谱快照迁移**：
  - 支持 `memory`（零依赖演示与集成测试）与 `neo4j` + MySQL（支持 `RDS_OPTIONAL=true` 纯图谱降级启动）；
  - 支持 `GET /exportGraph` 导出与 `POST /importGraph` 幂等导入 JSON 快照，支持 `GET /graph?label=<table>` 按表过滤。
- **零外部 CDN 内嵌 Web 控制台**：通过 `//go:embed` 将交互式 SVG 图谱画布与管理面板直接打包进后端二进制文件，访问 `/` 即可使用。
- **生产安全与可观测性**：
  - 全链路参数化 Cypher / SQL 与正则标识符校验（`^[a-zA-Z_][a-zA-Z0-9_]*$`）；
  - 强制拦截空删除条件（如 `POST /deleteNodes` 传 `[{}]` 直接返回 HTTP 400）；
  - 中间件自动生成/透传 `X-Request-ID` 响应头与结构化访问日志，支持 CORS。

---

## 系统架构与图建模原理

```mermaid
flowchart LR
    UI["Web 控制台 (SVG 画布)"] --> API["Hertz HTTP 服务 (:8888)"]
    Client["外部 API / curl 客户端"] --> API
    API --> Mid["中间件 (Request-ID / CORS / 错误捕获)"]
    Mid --> Svc["业务层 (入度裁剪 / SQL 生成 / RDS 同步 / 导入导出)"]
    Svc --> GraphStore["GraphStore 接口"]
    Svc --> RDSStore["RDSStore 接口"]
    GraphStore --> Neo4j["Neo4j 5 (Cypher 参数化)"]
    GraphStore --> Mem["MemoryStore (内置示例 & 测试)"]
    RDSStore --> MySQL["MySQL 8 (information_schema)"]
    RDSStore --> Mem
```

### 节点与边建模约定

| 元素 | 字段 / 属性 | 含义说明 |
|---|---|---|
| 节点（字段） | `label` | 所属数据库表名（如 `orders`） |
| 节点（字段） | `name` / `properties.name` | 字段列名（如 `user_id`） |
| 节点（字段） | `unique` | 布尔值，是否为单列主键或唯一键（`PRI`/`UNI`） |
| 节点（字段） | `degree` | 到达该字段所需的最少不同入边数量（默认 `1`，复合主键非主键列自动推断为 `>= 2`） |
| 边（`SAME_TABLE`） | `from_node -> to_node` | 同表内字段连通边（不生成 SQL `JOIN`） |
| 边（`FK` / `INFERRED_FK`） | `from_node -> to_node` | 跨表外键关联边（生成 SQL `JOIN ... ON` 条件） |

### 固定点入度裁剪原理

当用户提交起点字段集合 $S$ 与终点字段集合 $T$ 时：
1. 图存储层检索 $S$ 到 $T$ 在跳数范围 `[min, max]` 内的无环简单路径（按路径长度升序；若同一字段同时位于 $S$ 与 $T$ 且未限定 `is_direct=true`，也支持 0 跳查询）；
2. 从 $S$ 出发执行单调前向可达闭包：仅统计来自**已可达节点**的去重入边数，仅当节点 $v$ 的可达入边数达到 `v.degree` 时才将 $v$ 标记为可达（防止 `A(degree>=2) <-> B(degree>=2)` 等互引环路互相“自举”通过校验）；
3. 剔除所有包含不可达节点或不可达边端点的路径，并迭代收敛直到存活路径集合不再变化；
4. 基于最小覆盖路径集生成精简 SQL，并为每条有效路径附带中文推导步骤与独立 SQL（经过 `degree > 1` 复合节点时自动拉取必要的 sibling 依赖路径）。

---

## 项目目录结构

```text
songKey/
├── .env.example                 # 环境变量示例配置
├── .gitignore
├── README.md
├── docker-compose.yml           # MySQL 8 + Neo4j 5 + songKey 一键编排
├── docker/
│   └── mysql/
│       └── init.sql             # 演示库表初始化脚本（含外键与复合主键）
└── backend/
    ├── Dockerfile               # 多阶段构建镜像（golang:1.23-alpine -> alpine:3.20）
    ├── go.mod / go.sum          # Go 1.23 + Hertz v0.9.5 + Neo4j v5 + GORM
    ├── main.go                  # 启动入口、存储初始化与连接池优雅关闭
    ├── router.go                # 路由注册与内嵌 Web 静态资源托管
    ├── router_test.go           # 全接口 HTTP 集成测试
    ├── config/                  # .env 与环境变量解析
    ├── constants/               # 状态码与错误消息常量
    ├── controller/              # HTTP 请求解析与响应封装
    ├── dao/
    │   ├── store.go             # GraphStore & RDSStore 抽象接口
    │   ├── graph/               # Neo4j 参数化 Cypher 构造器、事务封装与测试
    │   ├── rds/                 # MySQL information_schema 查询与线程安全切库
    │   └── memory/              # 线程安全内存图/RDS 实现（含预置电商示例库）
    ├── domain/                  # 领域模型、JSON 解析与单元测试
    ├── global/                  # 全局配置与活跃实例引用
    ├── manage/                  # Cypher 模板初始化
    ├── myUtils/                 # X-Request-ID 日志、CORS、错误处理与标识符校验
    ├── mcpserver/               # 原生 MCP Server（Streamable HTTP /mcp 与 Stdio --mcp）
    ├── resource/                # 内嵌 QueryPath.cypher 模板（//go:embed）
    ├── services/                # 固定点路径裁剪、SQL 生成、RDS 同步、快照导入导出与测试
    └── web/                     # 零 CDN 嵌入式前端（HTML / CSS / 原生 SVG 画布 / 控制台逻辑）
├── .agents/skills/
│   └── songkey-graph-sql/       # 外部 Agent 可直接加载的 Skill 与 Python CLI 回退脚本
└── mcp/                         # MCP 客户端即用配置示例（HTTP / Stdio）
```

---

## 快速启动

### 方式一：Memory 演示模式（无需安装 Neo4j / MySQL）

**本地直接运行（需 Go 1.23+）：**

```bash
cd backend
SONGKEY_STORAGE_MODE=memory SONGKEY_ADDR=:8090 go run .
```

**或直接用 Docker 构建单容器体验：**

```bash
docker build -t songkey:local ./backend
docker run --rm -p 8090:8888 \
  -e SONGKEY_STORAGE_MODE=memory \
  -e SONGKEY_ADDR=:8888 \
  songkey:local
```

启动后浏览器访问：`http://localhost:8090/`

### 方式二：Docker Compose 一键编排（MySQL 8 + Neo4j 5 + songKey）

```bash
cp .env.example .env
# 按需修改 .env 中的密码与端口（默认 SONGKEY_STORAGE_MODE 若需对接容器内 Neo4j/MySQL 请设为 neo4j）
docker compose up -d --build
```

- MySQL 容器首次启动会自动执行 [`docker/mysql/init.sql`](docker/mysql/init.sql) 初始化 `songkey` 示例库；
- Web 控制台与 API：`http://localhost:8090/`（可在页面「MySQL 同步」Tab 一键将示例库同步至 Neo4j）；
- Neo4j Browser：`http://localhost:7474/`

### 方式三：本地连接已有 Neo4j & MySQL

```bash
cp .env.example .env
# 在 .env 中设置 SONGKEY_STORAGE_MODE=neo4j 并填写 NEO4J_* / RDS_* 参数
# 若暂未启动 MySQL、仅使用图谱功能，可设置 RDS_OPTIONAL=true
cd backend && go run .
```

---

## 环境变量说明

| 变量名 | 默认值 | 说明 |
|---|---|---|
| `SONGKEY_ADDR` | `:8888` | HTTP 服务监听地址 |
| `SONGKEY_STORAGE_MODE` | `neo4j` | 存储模式：`memory`（内置示例）或 `neo4j`（生产模式） |
| `NEO4J_URI` | `bolt://localhost:7687` | Neo4j Bolt 连接地址 |
| `NEO4J_USERNAME` | `neo4j` | Neo4j 用户名 |
| `NEO4J_PASSWORD` | `""` | Neo4j 密码 |
| `NEO4J_DATABASE` | `""` | 可选 Neo4j 数据库名（为空使用默认库） |
| `RDS_HOST` | `127.0.0.1:3306` | MySQL 连接地址 |
| `RDS_USERNAME` | `root` | MySQL 用户名 |
| `RDS_PASSWORD` | `""` | MySQL 密码 |
| `RDS_DB_NAME` | `songkey` | 默认连接的 MySQL 数据库名 |
| `RDS_PARAMS` | `charset=utf8mb4&parseTime=True&loc=Local` | MySQL DSN 查询参数 |
| `RDS_OPTIONAL` | `false` | 设为 `true` 时，MySQL 不可达仅告警并降级为纯图谱模式启动 |
| `SONGKEY_QUERY_CYPHER_PATH` | `""` | 可选：覆盖内置 `QueryPath.cypher` 路径查询模板文件 |
| `SONGKEY_CYPHER_MAP_PATH` | `""` | 可选：加载外部 `CypherMap.json` 路径映射 |
| `SONGKEY_PORT` | `8090` | `docker-compose.yml` 宿主机 HTTP 映射端口 |
| `MYSQL_PORT` | `3307` | `docker-compose.yml` 宿主机 MySQL 映射端口 |
| `MYSQL_ROOT_PASSWORD` | `songkey_mysql_pass` | `docker-compose.yml` MySQL Root 密码 |

---

## API 参考与实战示例

### 统一响应格式与链路追踪

所有接口均返回以下 JSON 结构，并在响应头自动附带 `X-Request-ID`（支持客户端透传）：

```json
{
  "status_code": 200,
  "status_msg": "success",
  "attach": {
    "result": {}
  }
}
```

### 接口总览

| 分组 | 方法与路径 | 说明 |
|---|---|---|
| **系统与快照** | `GET /` | 内嵌 Web 可视化控制台 |
| | `GET /ping` | 简单探活（返回 `{"message": "pong"}`） |
| | `GET /health` | 返回当前运行模式（`memory`/`neo4j`）、图存储与 RDS 连通状态 |
| | `GET /graph` | 获取全量节点与关系（支持 `?label=<table>` 按表过滤） |
| | `GET /exportGraph` | 导出图谱 JSON 快照（`GraphSnapshot`） |
| | `POST /importGraph` | 幂等导入图谱快照（默认合并；传 `mode: "replace"` 或 `?mode=replace` 可校验通过后替换全图） |
| | `POST /clearGraph` | 清空当前图谱中的全部节点与关系并返回删除计数 |
| **节点 CRUD** | `POST /createNode` | 批量或单个创建字段节点（支持对象或数组） |
| | `POST /matchNode` | 按 `id` / `label` / `unique` / `degree` / `properties` 检索节点 |
| | `POST /setNode` | 按 `id` 或 `(label, name)` 批量更新节点标签、属性、`unique` 与 `degree` |
| | `POST /deleteNodes` | 按条件/ID 级联删除节点及关联边（空条件返回 `400`） |
| **关系 CRUD** | `POST /createRelation` | 在两个已有节点 ID 间创建有向关系 |
| | `POST /matchRelation` | 按关系类型、起止节点条件或属性检索关系 |
| | `POST /setRelation` | 按关系 `id` 或 `(from_node, to_node, type)` 选择器更新属性与 `to_node_is_unique` |
| | `POST /deleteRelations` | 按 `ids` 数组或 `relations` 条件删除边（空条件返回 `400`） |
| **路径与 SQL** | `POST /queryPath` | 按数字 ID 或 `"表.字段"` 查询入度可达路径，支持 `mysql`/`postgres`/`ansi` SQL 方言 |
| | `POST /generateSql` | 基于起终点或直接传入子图生成多方言 `LEFT`/`INNER JOIN` SQL |
| | `POST /impactAnalysis` | 按节点 ID 或 `"表.字段"` 进行上下游影响分析（返回受影响表与分层跳数） |
| **RDS 与 DDL** | `GET /getTableMessage` | 获取当前 MySQL 数据库的全部表名 |
| | `POST /getFieldMessage` | 查询指定表数组（如 `["users","orders"]`）的字段结构 |
| | `GET /ChangeRdsDb?dbName=xxx` | 线程安全切换 MySQL 数据库（兼容别名 `/changeRdsDb`） |
| | `POST /syncRdsToGraph` | 一键同步指定表或全库字段、表内连通、外键与逻辑推断边（增量重同步会自动清理已删除列与已移除声明外键，保留自定义属性/边；支持 `clear_existing: true` 先清空再同步） |
| | `POST /importDdl` | 离线解析 `CREATE TABLE`（含 `CREATE TABLE ... LIKE`）、`CREATE TABLE ... PARTITION OF`（作为合法无操作跳过）、`DROP TABLE [IF EXISTS]`、`DROP INDEX [IF EXISTS]`、`ALTER INDEX [IF EXISTS] ... RENAME TO`、`TRUNCATE [TABLE]`（作为合法无操作跳过）、`ALTER TABLE ADD / MODIFY / CHANGE / RENAME [AS / INDEX / KEY / CONSTRAINT / COLUMN] / DROP [COLUMN / PRIMARY KEY / FOREIGN KEY / CONSTRAINT / INDEX]`、PostgreSQL `ALTER COLUMN`（`SET/DROP NOT NULL`、`SET/DROP DEFAULT`、`ADD GENERATED ... AS IDENTITY`）、`GENERATED ... AS (...)` 与简写 `AS (...)` 生成列、`RENAME TABLE`、`CREATE [UNIQUE / FULLTEXT / SPATIAL] INDEX`、`COMMENT ON COLUMN`（支持 `$$...$$` 与 `E'...'`）与 SQLite `AUTOINCREMENT`（含行内 `REFERENCES`、复合主键 `degree` 与函数索引过滤）并幂等导入图谱（支持 `clear_existing: true` 校验成功后清空再导入） |

### `curl` 实战示例

**1. 按 `"表.字段"` 直接查询路径并生成 SQL（支持复合入度）：**

```bash
curl -s -X POST http://localhost:8090/queryPath \
  -H "Content-Type: application/json" \
  -d '{
    "start_fields": ["users.id", "roles.id"],
    "end_fields": ["user_roles.granted_at"],
    "min": 1,
    "max": 6,
    "join_type": "LEFT"
  }'
```

**2. 一键同步 RDS 元数据到图数据库（含 `*_id` 逻辑外键推断）：**

```bash
curl -s -X POST http://localhost:8090/syncRdsToGraph \
  -H "Content-Type: application/json" \
  -d '{
    "tables": [],
    "import_foreign_keys": true,
    "link_table_fields": true,
    "infer_relations": true
  }'
```

**3. 创建节点与关系：**

```bash
curl -s -X POST http://localhost:8090/createNode \
  -H "Content-Type: application/json" \
  -d '[{"label":"invoices","name":"order_id","unique":false,"degree":1,"properties":{"type":"bigint"}}]'

curl -s -X POST http://localhost:8090/createRelation \
  -H "Content-Type: application/json" \
  -d '{"from_node":{"id":27},"to_node":{"id":6},"type":"FK","to_node_is_unique":true}'
```

**4. 导出与导入图谱快照：**

```bash
curl -s http://localhost:8090/exportGraph | jq '.attach.result' > snapshot.json
curl -s -X POST http://localhost:8090/importGraph \
  -H "Content-Type: application/json" \
  -d @snapshot.json
```

---

## AI Agent 集成（MCP Server 与 Agent Skill）

为了方便 Claude Code、Cursor、Codex、Antigravity、Windsurf 等外部 AI Agent 直接调用 **songKey** 完成「图谱建模 → 路径求解 → 多方言 SQL 生成 → 变更影响评估」，项目内置了零第三方依赖的 **原生 MCP Server** 与标准 **Agent Skill**。

### 1. MCP Server 接入（支持 Streamable HTTP 与 Stdio 双传输）

- **Streamable HTTP（推荐用于随 Web/Docker 服务常驻接入）**：启动 HTTP 服务后直接指向 `POST /mcp`（如 `http://127.0.0.1:8090/mcp`），可参考 [`mcp/mcp_config.http.example.json`](mcp/mcp_config.http.example.json)：
  ```json
  {
    "mcpServers": {
      "songkey": {
        "url": "http://127.0.0.1:8090/mcp"
      }
    }
  }
  ```
- **本地 Stdio（无需开放端口，按需拉起进程）**：通过 `--mcp` 参数（或 `SONGKEY_RUN_MODE=mcp`）启动标准输入输出 MCP 服务，诊断日志全部定向至 `stderr`，配置模板见 [`mcp/mcp_config.stdio.example.json`](mcp/mcp_config.stdio.example.json)：
  ```bash
  # 二进制直接运行
  SONGKEY_STORAGE_MODE=memory ./songkey --mcp

  # 或通过 Docker 容器 Stdio 运行
  docker run -i --rm -e SONGKEY_STORAGE_MODE=memory songkey:local --mcp
  ```

**暴露的 MCP 能力清单**：
- **10 个 MCP Tools**：`songkey_get_graph`（支持 `summary_only=true` 低 Token 摘要）、`songkey_query_path`、`songkey_generate_sql`、`songkey_impact_analysis`、`songkey_import_ddl`、`songkey_sync_rds`、`songkey_inspect_rds`、`songkey_manage_node`、`songkey_manage_relation`、`songkey_graph_snapshot`。
- **3 个 MCP Resources + 1 个 Resource Template**：`songkey://graph/summary`、`songkey://graph/snapshot`、`songkey://health` 及 `songkey://graph/table/{label}`。
- **3 个 MCP Prompts**：`join_tables_sql`、`analyze_column_change`、`model_schema_from_ddl`。

### 2. Agent Skill（渐进式工作流 + Python 零依赖 CLI）

- 仓库内置标准工作区 Skill：[`/.agents/skills/songkey-graph-sql/SKILL.md`](.agents/skills/songkey-graph-sql/SKILL.md)，支持自动发现并在 MCP 可用时优先调用 `songkey_*` 工具。
- 当宿主环境未挂载 MCP 时，Agent 可直接调用零依赖（仅 Python 3 标准库）脚本 [`.agents/skills/songkey-graph-sql/scripts/songkey_cli.py`](.agents/skills/songkey-graph-sql/scripts/songkey_cli.py)：
  ```bash
  python3 .agents/skills/songkey-graph-sql/scripts/songkey_cli.py --url http://127.0.0.1:8090 graph --summary
  python3 .agents/skills/songkey-graph-sql/scripts/songkey_cli.py --url http://127.0.0.1:8090 query-path --start users.id,roles.id --end user_roles.granted_at --dialect postgres
  python3 .agents/skills/songkey-graph-sql/scripts/songkey_cli.py --url http://127.0.0.1:8090 generate-sql --start users.id --end categories.name --dialect mysql --sql-only
  python3 .agents/skills/songkey-graph-sql/scripts/songkey_cli.py --url http://127.0.0.1:8090 impact orders.user_id --direction both
  python3 .agents/skills/songkey-graph-sql/scripts/songkey_cli.py --url http://127.0.0.1:8090 import-graph --file snapshot.json --replace
  python3 .agents/skills/songkey-graph-sql/scripts/songkey_cli.py --url http://127.0.0.1:8090 update-node --field orders.total_amount --degree 2 --comment "订单总额"
  python3 .agents/skills/songkey-graph-sql/scripts/songkey_cli.py --url http://127.0.0.1:8090 link --from orders.user_id --to users.id --type FK --not-to-unique
  python3 .agents/skills/songkey-graph-sql/scripts/songkey_cli.py --url http://127.0.0.1:8090 update-relation --from orders.user_id --to users.id --type FK --props '{"note":"owner"}'
  python3 .agents/skills/songkey-graph-sql/scripts/songkey_cli.py --url http://127.0.0.1:8090 delete-node --table legacy_tbl
  python3 .agents/skills/songkey-graph-sql/scripts/songkey_cli.py --url http://127.0.0.1:8090 inspect-rds --database analytics_demo --tables events,sessions
  python3 .agents/skills/songkey-graph-sql/scripts/songkey_cli.py --url http://127.0.0.1:8090 clear-graph
  ```

---

## Web 控制台使用指南

访问 `http://localhost:8090/` 即可打开内嵌三栏控制台：

1. **左侧功能面板**：
   - **路径 & SQL**：支持多选起点/终点字段（或一键运行预置演示场景），设置跳数范围、`LEFT`/`INNER JOIN` 与 **SQL 方言**（`MySQL` / `PostgreSQL` / `ANSI`），点击任一路径卡片可在画布高亮该路径并切换查看该条路径专属 SQL（支持「综合 SQL」恢复与「复制 SQL」）。
   - **节点 & 关系**：可视化创建字段节点与关系，支持「同时创建反向边（双向外键）」。
   - **MySQL**：切换数据库、点击表名预览字段类型、勾选表并配置外键/表内连通/`*_id` 推断后一键同步。
   - **DDL 导入**：无需直连数据库，直接粘贴 `CREATE TABLE`、`ALTER TABLE ADD COLUMN / PRIMARY KEY / UNIQUE / FOREIGN KEY`、`CREATE [UNIQUE] INDEX` 与 `COMMENT ON COLUMN` DDL（兼容行内 `REFERENCES`、PostgreSQL `pg_dump` dollar-quoted 块与复合主键 `degree`，或点击「填入示例」）即可自动解析并导入图谱。
2. **中央交互式 SVG 画布**：
   - 按表名自动分簇展示字段，高亮标识 `UNI`（唯一键）与 `deg > 1`（复合入度），悬浮字段可查看类型与注释详情；
   - 支持滚轮缩放、拖拽背景平移、**拖拽单节点或按表卡片整表拖拽**、按关键字搜索高亮、隐藏/显示表内 `SAME_TABLE` 连线、**一键清除高亮**、**导出 SVG** 与顶部 **导出 JSON / 导入 JSON** 快照迁移。
3. **右侧属性检查器**：
   - 点击画布节点或连线即可快速「设为起点 / 设为终点 / 设为连线端点」，支持一键触发 **下游影响 / 上游溯源 / 双向关联** 并在画布高亮受影响字段与波及表清单（支持一键清除高亮），或直接修改 `label`、`name`、`unique`、`degree` 与 JSON 属性并删除；点击画布空白或按 `Esc` 取消选中。

---

## 运行测试与校验

**本地环境（Go 1.23+ & Node.js）：**

```bash
cd backend
go vet ./...
go test -v -count=1 ./...

# 前端 JS 语法检查
node --check web/assets/graph.js
node --check web/assets/app.js
```

**使用 Docker 容器运行后端检查与全量测试（宿主机无需安装 Go）：**

```bash
docker run --rm \
  -v "$(pwd)/backend:/app" \
  -w /app \
  -e GOPROXY=https://mirrors.tencent.com/go,direct \
  golang:1.23-alpine \
  sh -c "go vet ./... && go test -v -count=1 ./..."
```
