# Design Proposal: Natural Language to SQL in the Chatbot (Agentic RAG over Documents and Databases)

---

## 1. Executive Summary

The chatbot today answers from one source: it retrieves chunks from the vector store through the similarity service, then makes a final LLM call. Questions that need structured data ("how many orders were returned last month?") or both sources ("which returns exceeded the limit in the returns policy?") cannot be answered.

This proposal adds **natural language to SQL** to the chatbot: users ask questions in plain language, and the LLM, which knows the database schema, translates them into SQL, runs the SQL on a Postgres database, and answers from the rows. The same request can also search the vector store, and the model aggregates both results.

It is delivered by extending the existing `/v1/chat/completions` endpoint with an **agentic mode**. The LLM is given two tools, `search_vector_store` and `query_sql_database` (the natural-language-to-SQL tool), and decides through native tool calling which to call, in what order, and how often. The chatbot runs the tool loop, aggregates the results, and returns the model's final answer.

Key points:

* **Natural language to SQL.** Users never write SQL. The model generates it from the question and the schema, and the SQL that ran can be returned for verification.
* **One endpoint.** Agentic mode is part of `/v1/chat/completions`. No new route and no UI change.
* **Model-gated.** Tool calling is enabled only for models that support it, and by default for the models that do.
* **Pluggable SQL source.** The chatbot depends on a small `SqlSource` interface. The first implementation is a database configured next to the chatbot. A catalog-managed datasource connector can be added later without changing the agent.
* **Safe by construction.** SQL is parsed and validated, run in a read-only transaction with a timeout and a row cap, and never trusted because of a prompt.
* **Graceful fallback.** If agentic mode is unavailable or fails, the chatbot falls back to the existing RAG path.

A working prototype exists on the `agenticRAG` branch. This proposal describes what to keep from it and what must change before it can ship.

## 2. Current State

### 2.1 Chat flow on `main`

`chat_completion` in `services/chatbot/app.py` runs: language detection, query-length validation, history truncation and query rephrasing, `search_only()` (an HTTP call to the similarity service), then one LLM call built by `query_vllm_payload()` in `services/common/llm_utils.py`.

* Retrieval is always performed, once, with the rephrased query.
* There is no way to reach structured data.
* Authentication is enforced by `AuthMiddleware` and `require_role("read")`. The vLLM API key is a deployment secret (`_vllm_api_key()`) and is never taken from the request.

### 2.2 The `agenticRAG` prototype

The prototype (7 commits, based on a `main` that is now far behind) demonstrates the approach:

| File | Role |
|---|---|
| `chatbot/orchestrator_agent.py` | Tool-call loop (default 6 iterations). Sends `messages` + `tools` to vLLM, dispatches `tool_calls`, appends `role: tool` results, stops on a plain answer. |
| `chatbot/tool_registry.py` | OpenAI-style schemas for `search_vector_store(query, top_k)` and `query_sql_database(sql)`. |
| `chatbot/vdb_agent.py` | Wraps `search_only()`. |
| `chatbot/sql_agent.py`, `common/sql_utils.py` | Regex `SELECT` check, schema summary from `information_schema`, 50-row cap. |
| `chatbot/app.py` | New non-streaming `POST /v1/agent/chat`. |
| Deployment, UI | vLLM `--enable-auto-tool-choice --tool-call-parser granite4`, `POSTGRES_*` env on the chatbot, nginx and `server.js` proxies, UI switched to the agent endpoint. |

It proves that native tool calling is enough. No custom ReAct prompt or separate router is needed, and the model can chain calls (for example use a SQL result to form a document search).

### 2.3 Gaps in the prototype

1. **Auth is out of date.** It forwards the caller's bearer token to vLLM as the API key. On `main` that would send a catalog token to vLLM. The endpoint must use `require_role` and `_vllm_api_key()`.
2. **SQL safety is weak.** The only check is `^\s*SELECT\b`. This allows `SELECT pg_sleep(...)`, `pg_read_file(...)`, `SELECT ... INTO`, and multiple statements. There is no read-only transaction, no `statement_timeout`, and no database-side row limit (all rows are fetched, then truncated). It connects as the `postgres` superuser to the application's own database.
3. **Schema handling is fixed.** It is cached for the process lifetime, covers only `public`, has no allowlist, and is injected into every system prompt.
4. **It bypasses the chat pipeline.** No query-length validation, no token budgeting of context and history, no language handling, no `include_docs`, no perf metrics, no streaming. Tool results are unbounded, so large chunks plus JSON rows can overflow the context window.
5. **No gating or fallback.** vLLM flags are hard-coded in two Podman templates. A model that cannot call tools fails on the first request. `AGENT_ENABLED` is defined but not checked.
6. **No tests.**

## 3. Goals and Non-Goals

### Goals

* Let users query their Postgres data in natural language: the model translates the question to SQL using the schema, and the answer is built from the rows.
* Let the model choose, per question, to search documents, run natural-language-to-SQL, or both, and answer from the aggregated results.
* Keep `/v1/chat/completions` as the single entry point and keep its request and response shapes.
* Keep existing behaviour unchanged when no SQL source is configured or the model does not support tool calling.
* Keep the SQL source abstract so a catalog connector can supply it later.
* Make the SQL path safe against model mistakes and prompt injection.

### Non-Goals

* Per-user authorization of data. With a shared database credential, every user who may chat can read everything that credential can read (see section 9).
* Write access to the database, or schema migration.
* A multi-database or federated SQL layer.
* A third tool (API or remote app agent). The tool registry allows adding one later.
* Streaming the tool phase (see section 7.4).

## 4. Proposed Architecture

```mermaid
flowchart TD
  U[Client] --> C["POST /v1/chat/completions"]
  C --> P["Existing pre-processing:<br/>auth, language, length check, history truncation"]
  P --> M{"Agentic mode active?<br/>(model supports tools AND SQL source configured)"}
  M -- no --> R["Existing RAG path (unchanged)"]
  M -- yes --> L["Agent loop (max N iterations)"]
  L -->|tool_calls| T{Dispatch}
  T --> V["search_vector_store → search_only() → similarity service"]
  T --> S["query_sql_database → SqlGuard → SqlSource.execute()"]
  V --> B["Bound result to token budget"]
  S --> B
  B --> L
  L -->|plain answer| A[Final response]
  L -. error / malformed tool call / max iterations .-> R
```

### 4.1 Single endpoint

`chat_completion` keeps its pre-processing (authentication, language detection, length validation, history truncation, concurrency limiter). It then chooses a path:

* **Agentic path** when agentic mode is active (section 6).
* **Classic path** otherwise. This is the current code, unchanged.

Rephrasing is skipped on the agentic path. The model sees the conversation history and writes its own tool queries, so a separate rephrase call is unnecessary.

The response shape is unchanged. With `include_docs=true`, the agentic path returns the retrieved chunks. It also returns the SQL statements that ran, in a field named `sql` next to `docs`, so users can verify the answer.

### 4.2 Tools

| Tool | Arguments | Behaviour |
|---|---|---|
| `search_vector_store` | `query`, optional `top_k` | Calls `search_only()` (similarity service, reranking, score threshold). Results are returned as numbered chunks with filenames. |
| `query_sql_database` (natural language to SQL) | `sql`, written by the model from the user's question and the schema | Validated by the SQL guard, executed through the `SqlSource`. Rows are returned as a compact table. Errors are returned as tool results so the model can correct the query. |

The tool list is built per request. `query_sql_database` is advertised only if a SQL source is configured. The system prompt includes the schema only when that tool is advertised.

### 4.3 Agent loop

1. Build messages: system prompt (language-aware, tool guidance, schema if present), truncated history, user query.
2. Call vLLM with `tools` and `tool_choice: "auto"`, using the shared LLM session and the deployment's API key.
3. If the response has `tool_calls`, execute them (independent calls in one response may run concurrently), append `role: tool` messages, and repeat.
4. If the response is plain text, return it.
5. Stop after `AGENT_MAX_ITERATIONS` (default 6). If a limit is hit, or a malformed tool call or error occurs, use the fallback in section 7.3.

Each tool result and the total context are bounded with the same tokenizer helpers `query_vllm_payload()` uses, so the agent cannot exceed the model's context length.

## 5. SQL Source Abstraction

The chatbot depends on this interface only:

```python
class SqlSource(Protocol):
    def describe(self) -> str: ...          # compact schema text for the prompt
    def allowed_tables(self) -> set[str]: ...   # allowlist used by the guard
    def execute(self, sql: str, max_rows: int) -> Rows: ...
```

`describe()` results are cached with a TTL, not for the life of the process, so schema changes become visible.

### Option A: Co-located database (first implementation)

The chatbot is configured with a Postgres endpoint and credentials through environment variables (the prototype's `POSTGRES_*` approach, using `common/db/connection.py`).

* Simple, and works today without catalog changes.
* **Must use a dedicated read-only role limited to the intended tables.** It must not use the `postgres` superuser, and it must not point at the application's own metadata database unless that is explicitly intended.
* One database per chatbot deployment.

### Option B: Catalog datasource connector

`docs/proposals/data-source-connectors/database-datasource-connector-proposal.md` already defines a `postgresql` provider and a `datasource` block in service metadata (`supported_providers`, `max_connections`, connect and disconnect through `/applications/:id/datasources/:datasource_id`). The `chat` service would declare an optional database datasource. The catalog would deliver connection parameters (secrets included) to the chatbot, which builds a `SqlSource` from them.

* Users connect their own Postgres through the catalog, and the catalog owns the credentials and connection test.
* Requires the catalog to deliver the parameters to a running service, as proposed for `forecast`, and a decision on how secrets reach the chatbot.
* No agent changes. Only a new `SqlSource` implementation is added.

### Recommendation

Ship Option A first, behind the interface. Add Option B as a second `SqlSource` implementation once the catalog database connector exists. Both options share the guard, the tools, and the loop.

## 6. Model Gating

Few models support tool calling, and each needs a matching vLLM parser. Agentic mode must therefore be tied to the model.

### 6.1 Model capability

Each LLM entry in a component's `models.yaml` (`ai-services/assets/components/llm/*/models.yaml`) gets an optional capability:

```yaml
- id: ibm-granite/granite-4.1-8b-fp8
  ...
  tool_calling:
    parser: granite4        # vLLM --tool-call-parser value
```

* The field is present only for models verified to support tool calling, and is set **by default for those models**. Models without it are unaffected.
* The correct parser per model must be confirmed against the vLLM version in use and validated with the evaluation set (section 10). `granite-3.3-8b-instruct` may need a different parser from Granite 4.x, or may not be suitable.
* Where the model is served externally (for example watsonx.ai), the same capability field describes whether tools can be used. No vLLM flag is involved.

### 6.2 Startup parameters

When the selected model has `tool_calling`, the deployment adds two parameters to vLLM:

```
--enable-auto-tool-choice --tool-call-parser <parser>
```

On Podman these are added to the vLLM command, and on OpenShift to the InferenceService `args`. In both cases it is one conditional block driven by the model's capability. For models without the capability, the parameters are not added.

Asset template changes are out of scope for this proposal's first iteration, which only fixes the contract (the `tool_calling.parser` field and the parameters above).

### 6.3 Chatbot activation

Agentic mode is active when both are true:

1. The deployment tells the chatbot the model supports tool calling (an environment setting derived from the same model capability, for example `AGENT_ENABLED`).
2. A SQL source is configured.

Otherwise the classic path runs. If a SQL source is not configured, the agent would have only the vector tool and bring no benefit over the classic path.

## 7. Behaviour Details

### 7.1 System prompt and language

The agent system prompt is English with an instruction to answer in the detected language of the user query. The classic prompts stay per-language and are untouched. Per-language agent prompts can be added later if quality requires it.

### 7.2 Citations and docs

Vector results are numbered with filename, so the model can cite them. `include_docs=true` returns the retrieved chunks and the SQL that ran, if any.

### 7.3 Fallback

The agent falls back to the classic RAG path, which runs the existing flow, when:

* tool calling is not enabled for the model or no SQL source is configured (decided before the loop),
* vLLM rejects the request because tools are unsupported,
* the model returns an unparseable tool call, or a tool name or argument not in the registry,
* the loop reaches the iteration limit without an answer,
* the SQL source is unreachable.

The fallback is logged with a reason. Errors that the model can fix itself (a SQL error, an empty result) are returned to the model instead, and do not trigger fallback.

### 7.4 Streaming

The first version returns non-streaming answers on the agentic path. The classic path continues to stream. Streaming the final answer is a follow-up. The options are: issue the last turn with `stream=true` and parse streamed tool calls, or run the tool phase non-streaming and make one extra tool-less streamed call.

### 7.5 Concurrency and limits

The agentic path uses the existing concurrency limiter. A request holds one slot for the full loop, and the iteration cap bounds LLM calls per request. Tool and SQL calls have their own timeouts.

## 8. SQL Guard

The guard is the security boundary. Prompt instructions are not relied on.

* **Parse** with `sqlglot` (Postgres dialect). Accept exactly one statement, which must be a `SELECT` (CTEs allowed). Reject everything else, including `INTO`, `FOR UPDATE`, and multiple statements.
* **Tables**: every referenced table must be in `allowed_tables()`.
* **Functions**: allow only a safe set (aggregates, string, date, math, window functions). Reject functions such as `pg_sleep`, `pg_read_file`, `lo_*`, `set_config`, `dblink`, and `pg_*` administration functions.
* **Execution**: a read-only transaction (`SET TRANSACTION READ ONLY`), `statement_timeout`, and `fetchmany(max_rows)` with a configured cap so a large result set is never fully loaded. Add a `LIMIT` when the model omits one.
* **Credential**: a database role with `SELECT` only on the allowed tables. The guard is defense in depth and the role is the final control.
* **Logging**: log the statement and row count. Never log result rows or credentials.
* **Prompt injection**: documents and database values are untrusted text. Because the tools are read-only and the SQL is validated, injected instructions cannot change data. They can still influence which data is read, which is why section 9 matters.

## 9. Security and Limitations

* **Shared credential.** Every user who may chat can read whatever the SQL role can read. Per-user or per-tenant row-level authorization is not provided. The SQL tool is therefore opt-in per deployment, and operators should expose only data suitable for all chat users.
* **Sensitive results leave the database** and are sent to the LLM. Row caps and the table allowlist limit exposure. Column-level allowlisting is a possible follow-up.
* **Authentication.** The endpoint keeps `AuthMiddleware` and `require_role("read")`. The vLLM key is the deployment secret.
* **Credentials at rest.** Option A uses deployment secrets, as the vLLM key does. Option B must define how catalog-held secrets reach the chatbot, following the existing service-token approach.
* **SSRF.** Only the configured source is contacted. The model cannot supply a host.

## 10. Testing and Evaluation

* **Unit tests** for the guard (accepted and rejected statement corpus), result bounding, tool dispatch, gating logic, and each fallback condition. They live in `services/chatbot/tests` and `services/common/tests`.
* **Integration test** against a Postgres container with a read-only role: a mixed-source question uses both tools, and a write attempt is rejected.
* **Evaluation set** of 50 to 100 questions labelled by expected route (vector, SQL, both, none) with expected SQL results. It is used to confirm tool-call reliability per model before a model is given the `tool_calling` capability.
* **Regression**: the classic path's existing tests must pass unchanged.

## 11. Dependencies

* **`sqlglot`** is added to `images/service-base/requirements.txt`. It requires a new `service-base` image build and a version bump in the service Containerfiles that use it. The chatbot Containerfile currently pins `service-base:v0.0.53`.
* `psycopg2` and `SQLAlchemy` are already in `service-base`.

## 12. Rollout Plan

Commits and PRs are split by layer, each building on the previous one:

1. **Guard and source.** `SqlSource` interface, the co-located implementation, the SQL guard, with unit tests. Add `sqlglot` to `service-base`.
2. **Agent core.** Tool registry, loop, result bounding, gating, fallback, with unit tests.
3. **Endpoint integration.** Wire agentic mode into `chat_completion`, settings, `include_docs` additions, and documentation. Port what is needed from the `agenticRAG` branch onto current `main`, because that branch cannot be merged as it is.
4. **Model capability and deployment parameters.** `tool_calling` field in `models.yaml` and the conditional vLLM startup parameters on Podman and OpenShift.
5. **Follow-ups.** Catalog connector `SqlSource` (Option B), streaming the final answer, per-language agent prompts, column allowlists.

## 13. Open Questions

* Which models are verified for tool calling, and with which parser each? This is decided by the evaluation set.
* For Option B, how are catalog-held database secrets delivered to the chatbot at runtime?
* Should the guard's function allowlist be configurable per deployment?
* Should `include_docs` be extended with the SQL statement, or should that be a separate parameter?
