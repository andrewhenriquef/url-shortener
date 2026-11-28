# Intent: URL shortener em Go

Data: 2026-11-15

## Prompt original

"Quero que me ajude a pensar na arquitetura de um url shortener em GO, a ideia aqui é simples, encurtar URL's e quando o usuário acessar a essa URL, vamos redicionar para a URL que foi encurtada, então precisamos de um crud para gerenciar novas urls e o redirect. Agora com esse contexto em mãos, me ajude a entender os aspectos desse app que tenho de prestar atenção e não listei por aqui primeiro"

Argumento da skill: "URL shortener em Go. Base: plano atual em /Users/andrewoliveira/.claude/plans/quero-que-me-ajude-bubbly-kitten.md (...)"

## Contexto

- O diretório `/Users/andrewoliveira/Documents/personalProjects/url-shortener` está vazio. O projeto começa do zero.
- Uma sessão anterior listou os aspectos que o usuário não tinha citado: geração de código, 301 vs 302, cache, segurança e abuso, ciclo de vida, analytics, persistência, estrutura Go, operação e escala.
- A sessão anterior gerou um plano de arquitetura. Esta entrevista revisou esse plano. Algumas decisões mudaram: o analytics ficou reduzido a um contador e não há purge físico.

## Perguntas e respostas

### Sessão anterior

- **P:** Qual o objetivo principal do projeto?
  **R:** "1 e 2". Quer dizer estudo de system design e projeto de portfólio.
- **P:** Qual estratégia gera o código curto?
  **R:** Random base62.
- **P:** Qual banco de dados?
  **R:** Postgres.
- **P:** Quais features extras entram no escopo?
  **R:** Auth/ownership, Expiração (TTL), Analytics de cliques. O alias customizado ficou de fora.

### Rodada 1

- **P:** Qual status HTTP o redirect usa?
  **R:** 302 Found.
- **P:** Qual cache usar no redirect?
  **R:** Redis cache-aside.
- **P:** Como o usuário se autentica no CRUD?
  **R:** API key.
- **P:** Quais dados o analytics coleta por clique?
  **R:** "sem analytics".
- **P:** O que acontece quando o usuário deleta um link?
  **R:** Soft delete e purge por job.
- **P:** Como funciona a expiração padrão?
  **R:** TTL padrão fixo.
- **P:** Como fazer o rate limit?
  **R:** Redis distribuído.
- **P:** O projeto tem interface para o usuário?
  **R:** Só API REST.

### Rodada 2

- **P:** Você confirma que o analytics sai do escopo?
  **R:** Só contador simples.
- **P:** Qual o valor do TTL padrão fixo?
  **R:** 7 dias.
- **P:** O usuário pode mudar a expiração?
  **R:** Sim, até um máximo.
- **P:** O job de limpeza também remove links expirados?
  **R:** "criar outro worker isolado só para isso".
- **P:** Quantos dias depois do soft delete o purge acontece?
  **R:** 7 dias.
- **P:** Como o job de limpeza roda?
  **R:** Binário separado `cmd/purge`.
- **P:** Um código removido pode voltar a ser usado?
  **R:** Não, nunca.
- **P:** Como o usuário recebe a API key?
  **R:** Comando admin (CLI/seed).
- **P:** O que acontece com o redirect quando o Redis cai?
  **R:** Fallback para o Postgres.
- **P:** O que acontece com o rate limit quando o Redis cai?
  **R:** Fail open.
- **P:** Onde o rate limit se aplica?
  **R:** Redirect por IP e criação por API key.

### Rodada 3

- **P:** Como o contador é incrementado?
  **R:** "the api endpoint triggers the counter async".
- **P:** Qual o teto da expiração customizada?
  **R:** 30 dias.
- **P:** Quando o worker de expirados remove o link?
  **R:** Após uma carência de 7 dias.
- **P:** Como o worker de expirados roda?
  **R:** Binário separado `cmd/expire`.
- **P:** Como guardar os códigos removidos (tombstone)?
  **R:** "no caso é soft delete, então deveria apenas configurar o purget_at ou deleted_at e manter os dados, não ?"
- **P:** Quais comandos o CLI admin tem?
  **R:** Criar usuário com key, revogar key e rotacionar key.
- **P:** Qual algoritmo de rate limit usar no Redis?
  **R:** Deixar como suposição em aberto.
- **P:** Quais limites usar?
  **R:** Configurável por env.

### Rodada 4

- **P:** O que o purge faz com o link 7 dias depois do delete ou da expiração?
  **R:** Sem purge físico. Por isso, `cmd/purge` e `cmd/expire` saem do escopo.
- **P:** O redirect incrementa o contador de forma async. Qual mecanismo?
  **R:** Channel e worker pool.

### Rodada 5

- **P:** Onde o contador aparece?
  **R:** "endpoint links e links/{code} e neles teremos o campo de click_count e outras informações relevantes".
- **P:** No shutdown, o que acontece com as contagens que ainda estão no channel?
  **R:** O sistema drena o channel antes de sair.
- **P:** Quais campos os endpoints GET retornam, além de click_count?
  **R:** Os campos básicos, last_clicked_at e o status calculado.
- **P:** A listagem mostra links deletados?
  **R:** Não por padrão. Um filtro mostra os deletados.

## Suposições em aberto

- O algoritmo do rate limit no Redis (sliding window, fixed window ou token bucket).

## Resumo

O usuário quer um URL shortener em Go para estudar system design e para o portfólio. A entrevista revisou um plano de arquitetura anterior e mudou duas partes. O analytics ficou só com um contador async e a data do último clique. O purge físico saiu: os dados ficam para sempre com soft delete. A auth usa API keys que só um CLI admin emite. O Redis faz o cache e o rate limit distribuído, e o sistema continua funcionando quando o Redis cai. O algoritmo de rate limit ficou em aberto.

## Entendimento compartilhado

- **Objetivo**: estudo de system design e portfólio.
- **Código curto**
  - Random base62, 7 chars.
  - Um código nunca volta a ser usado. O `UNIQUE` garante isso, porque não há remoção física.
- **Redirect `GET /{code}`**
  - Status: `302 Found`.
  - Cache: Redis cache-aside.
    - Se o Redis cair, o sistema consulta o Postgres.
  - Contador: async.
    - O handler manda o code para um channel bufferizado.
    - Um worker pool agrega as contagens e faz UPDATE em lote de `click_count` e `last_clicked_at`.
    - No graceful shutdown, o sistema drena o channel antes de sair.
- **Storage**: Postgres.
- **Auth**
  - API key por usuário no header `Authorization: Bearer`. O banco guarda só o hash.
  - Ownership: só o dono gerencia os próprios links.
  - Emissão: o CLI admin cria usuário com key, revoga key e rotaciona key. Não há signup público.
- **Ciclo de vida**
  - TTL padrão: 7 dias.
    - O usuário pode definir `expires_at` até no máximo 30 dias.
    - Um link expirado retorna `410`.
  - Delete: soft delete com `deleted_at`.
    - Um link deletado retorna `404`.
  - Purge físico: não existe. Os dados ficam para sempre. Não há `cmd/purge` nem `cmd/expire`.
- **API**
  - Só REST, sem interface web.
  - `GET /links` e `GET /links/{code}` retornam code, short_url, original_url, created_at, expires_at, click_count, last_clicked_at e status (`active`, `expired` ou `deleted`).
  - A listagem esconde links deletados por padrão. O filtro (ex.: `?status=deleted`) mostra os deletados.
- **Analytics**: só click_count e last_clicked_at. Sem referer, UA e geo.
- **Rate limit**
  - Fica no Redis e vale para todas as instâncias.
  - Escopo: criação de links por API key e redirect por IP.
  - Os limites são configuráveis por env.
  - Se o Redis cair, o sistema permite as requisições (fail open).
  - Algoritmo: **em aberto**.

## Intenção

Construir uma API REST em Go que encurta URLs e redireciona com `302`. O projeto é para estudo de system design e para portfólio.

O usuário autenticado por API key cria, lista, vê, atualiza e deleta os próprios links. A API key vem de um CLI admin.

Os links expiram em 7 dias por padrão. O usuário pode estender a expiração até 30 dias. O delete é soft, os dados nunca são removidos e um código nunca volta a ser usado.

O redirect usa o Redis como cache, com fallback para o Postgres. O redirect conta cliques de forma async, com channel e worker pool, e drena o channel no shutdown. O rate limit fica no Redis, vale para todas as instâncias e permite as requisições se o Redis cair.

**Fora do escopo**:
- alias customizado;
- analytics detalhado (referer, UA, geo);
- purge e workers de limpeza;
- signup público;
- interface web e CLI de cliente.

**Pronto significa**: todas as decisões acima estão implementadas e testadas. O redirect retorna `302`, `404` ou `410` de forma correta. O contador reflete os cliques. O rate limit e o fallback do Redis funcionam.
