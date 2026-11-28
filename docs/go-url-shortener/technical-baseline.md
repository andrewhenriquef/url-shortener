# Technical Baseline — go-url-shortener

Decisões técnicas transversais, fechadas com o autor em 2026-11-20 antes do implementation-planning. Toda story segue este baseline; detalhes específicos de cada story ficam no `## Implementation Details` dela.

## Stack

| Tema | Decisão |
|---|---|
| Linguagem | Go (versão estável atual) |
| Router HTTP | `chi` |
| Acesso ao Postgres | `pgx` + `sqlc` (SQL à mão, código tipado gerado) |
| Migrations | `goose` |
| Cache / rate limit | Redis (cliente `go-redis`) |
| Logs | `log/slog` em JSON |
| Métricas | Prometheus, endpoint `/metrics`, prefixo `shortener_` |
| Load test | k6 |
| Proxy | Traefik na frente de 2+ instâncias da API (docker compose) |
| CLI admin | Binário próprio (`cmd/admin`), conecta direto em Postgres e Redis, reusa a camada de service. Sem endpoints HTTP de admin. |

## Layout (por camada)

```
cmd/api        # servidor HTTP
cmd/admin      # CLI admin
internal/config      # leitura de env
internal/handler     # handlers HTTP + middlewares (auth, rate limit, real IP)
internal/service     # regras de negócio (LinkService, UserService, ClickCounter, RateLimiter)
internal/repository  # queries sqlc + wrappers
internal/cache       # cache-aside de links e status de dono
migrations/          # goose
loadtest/            # scripts k6
```

## Vocabulário compartilhado (nomes canônicos)

- Entidades: `User`, `APIKey`, `Link`.
- Tabelas: `users`, `api_keys`, `links`.
- `users.id`: ID gerado pelo sistema (o mesmo ID que o CLI admin usa).
- `links` tem pelo menos: `code` (único, nunca reutilizado), `owner_id`, `original_url`, `created_at`, `expires_at`, `deleted_at`, `deleted_by` (`owner` | `admin`), `click_count`, `last_clicked_at`.
- Status calculado do link: `active` | `expired` | `deleted` (`deleted` vence `expired`).

## Invalidação imediata do cache

- O cache guarda o link com `owner_id`: chave `link:{code}`.
- O status do dono fica numa chave própria: `user:{id}:status` (`active` | `revoked`).
- O redirect lê as duas chaves numa ida só ao Redis, com um script Lua: `GET link:{code}`, extrai o `owner_id`, `GET user:{owner_id}:status`. Um `MGET` não funciona, porque o `owner_id` só aparece depois de ler o link.
- Revogar ou reemitir key = 1 escrita em `user:{id}:status`. Não percorre os links.
- Delete, restore e update de `expires_at` = `DEL link:{code}` depois do commit no Postgres.
- Não há cache local em memória por instância, porque ele quebraria a invalidação imediata entre instâncias.

## Rate limit

- Token bucket num script Lua atômico no Redis, com o tempo lido de `TIME` do Redis.
- Chaves: `rl:create:{user_id}`, `rl:redirect:{ip}`, `rl:authfail:{ip}`.
- Capacidade e recarga por escopo, via env.
- Fail open quando o Redis falha.

## IP real

- Traefik define `X-Forwarded-For`. A API confia nesse header só quando a requisição vem da rede do proxy (lista de CIDRs confiáveis via env). Fora disso, usa `RemoteAddr`.

## Convenções de API

- Erro JSON: `{"error": {"code": "<snake_case>", "message": "<texto>"}}`.
- `404` e `410` do redirect respondem com um corpo curto nesse mesmo formato.
- Um link de outro dono responde igual a um link inexistente (`404`).
- `429` leva o header `Retry-After`.
- Auth: `Authorization: Bearer <key>`. O banco guarda só o hash da key.

## Invalidação: implementação única (fechada no implementation-planning, 2026-11-20)

- `LinkCache.Invalidate(ctx, code)` é a única forma de invalidar um link. As stories 6, 7 e 8 usam o mesmo método.
  1. `DEL link:{code}` logo depois do commit, com retry curto (50, 100 e 200 ms).
  2. Um segundo `DEL` depois de `CACHE_INVALIDATE_SECOND_DEL_DELAY` (padrão 1s). Esse valor é maior que `REDIRECT_DB_TIMEOUT` + `REDIS_OP_TIMEOUT`, o que fecha a corrida do cache-aside: um redirect que leu o Postgres antes do commit não consegue regravar o estado antigo.
- `LinkCache.Wait()` bloqueia até os segundos `DEL` pendentes rodarem. A API chama no graceful shutdown, e o CLI admin chama antes de sair.
- O redirect lê `link:{code}` e `user:{owner_id}:status` com um script Lua, numa ida ao Redis. Isso funciona em Redis single, mas não em Redis Cluster.
- O redirect preenche `user:{id}:status` com `SET NX`. O CLI grava com `SET` simples, então a escrita do admin sempre vence.

## Exit codes do CLI admin (todos os comandos)

| Exit | Significado |
|---|---|
| 0 | sucesso, inclusive operação idempotente sem mudança |
| 1 | infraestrutura ou erro inesperado (ex.: Postgres fora; nada foi alterado) |
| 2 | uso inválido (comando, flag ou argumento) |
| 3 | não encontrado (`user_not_found`, `link_not_found`) |
| 4 | recusado pelo estado atual (`user_revoked`, `user_active`, `link_not_deleted`, `link_deleted_by_owner`) |
| 5 | banco alterado, mas o cache não foi atualizado (repetir o comando, ou rodar `sync-cache`) |

## Rotas da API do dono (sem prefixo)

`POST /links`, `GET /links`, `GET /links/{code}`, `PATCH /links/{code}`, `DELETE /links/{code}`, `POST /links/{code}/restore`. O redirect é `GET /{code}`. `/metrics` e `/healthz` ficam numa porta interna (`METRICS_ADDR`), porque têm 7 caracteres e colidiriam com um code.
