# PRD — URL Shortener em Go

## Document Information

- **Tag:** go-url-shortener
- **Data:** 2026-11-15
- **Status:** Revisado (pm-reviewer, tech-lead-reviewer, qa-reviewer — 1 rodada)
- **Fontes:** `docs/go-url-shortener/intent.md`, entrevista de PRD (2026-11-15), rodada de review (2026-11-15)

### Change Log

| Data | Mudança |
|---|---|
| 2026-11-15 | Primeira versão, a partir do intent e da entrevista de PRD |
| 2026-11-15 | Entrevista de PRD confirmou escopo ausente no intent: restauração pelo dono, moderação pelo admin (listar/deletar/restaurar), revogação derruba links (404) e reemissão traz de volta, metas de 90% de cobertura e p99 < 100ms a 5.000 req/s, e rate limit com **token bucket** (fecha a suposição em aberto do intent) |
| 2026-11-15 | Review: precedência de status, Postgres fora, invalidação imediata, condições do load test, prioridade do redirect sobre o contador, 2+ instâncias, moderação assume delete do dono, rotação recusada para revogado, ID gerado, rate limit em auth inválida, vida mínima de 1 min, escopo de auto-referência e destino malicioso fora do escopo |
| 2026-11-29 | Meta de cobertura de testes sobe de 90% para 100% de statement coverage |

## Table of Contents

1. Executive Summary
2. Problem Statement
3. Target Users & Personas
4. Strategic Context
5. Solution Overview
6. Success Metrics
7. User Stories & Requirements
8. Out of Scope
9. Dependencies & Risks
10. Open Questions

---

## 1. Executive Summary

Vamos construir uma **API REST de encurtamento de URLs em Go** para **desenvolvedores que precisam de links curtos gerenciáveis** (e para o próprio autor, como estudo de system design e peça de portfólio). Ela resolve o problema de **compartilhar URLs longas com controle de expiração, contagem de cliques e posse**, e dá ao operador meios de **conter abuso sem perder dados**. O resultado esperado é um serviço que **redireciona com p99 < 100ms sob 5.000 req/s** (meta obrigatória), roda em 2+ instâncias, continua funcionando quando o cache cai, protege-se de abuso com rate limit distribuído e documenta cada trade-off num repositório público.

---

## 2. Problem Statement

### Who Has This Problem?

- **Dono de links:** desenvolvedor/integrador que quer gerar links curtos via API, com prazo de validade e saber quantas vezes foram usados.
- **Visitante:** qualquer pessoa que clica num link curto e espera chegar rápido ao destino divulgado.
- **Operador (admin):** quem mantém o serviço e precisa conter usuários mal-intencionados.
- **Autor do projeto:** quer praticar system design com um problema clássico de entrevista e mostrar o resultado no portfólio.

### What Is the Problem?

- URLs longas são difíceis de compartilhar e não dão controle depois de publicadas (não expiram, não contam acessos, não podem ser retiradas do ar).
- Um serviço de links aberto atrai abuso: geração em massa de links e divulgação de destinos maliciosos.
- Para o autor: falta um projeto prático que exercite cache, consistência entre instâncias, concorrência, rate limit distribuído e degradação graciosa, com decisões documentadas.

### Why Is It Painful?

- **Dono:** sem expiração e sem remoção, um link publicado vive para sempre, mesmo quando o destino não deveria mais ser acessível. Sem contador, não sabe se o link foi usado.
- **Visitante:** redirect lento ou fora do ar quebra a experiência; um link que muda de destino depois de divulgado quebra a confiança.
- **Operador:** sem controle de abuso, um usuário mal-intencionado pode gerar links em massa ou divulgar destinos maliciosos, e o operador não tem como tirá-los do ar sem perder dados.
- **Autor:** conhecimento de system design só em teoria não demonstra capacidade de executar.

### Evidence

- 🔶 **Assumption:** projeto pessoal; não há dados de clientes. O problema de negócio é o padrão de mercado (bit.ly, TinyURL). A evidência real é o objetivo declarado do autor: "estudo de system design e projeto de portfólio" (intent.md).

---

## 3. Target Users & Personas

### Primary Persona: Dono de links (Dev integrador)

- **Quem:** desenvolvedor que chama a API REST a partir de scripts ou outros sistemas.
- **Acesso:** API key emitida pelo admin. Não existe signup público.
- **Objetivos:** criar link curto, definir validade, ver contagem de cliques, retirar link do ar e, se preciso, trazer de volta.
- **Dores:** links que não expiram, falta de visibilidade de uso.
- **Comportamento:** só usa a API; não há interface web nem CLI de cliente.

### Secondary Persona: Visitante

- **Quem:** pessoa anônima que acessa `/{code}`.
- **Objetivo:** chegar ao destino sem atrito.
- **Expectativa:**
  - link ativo → redireciona, sempre para o mesmo destino que foi divulgado;
  - link expirado → mensagem curta de que o link expirou;
  - link inexistente/removido → mensagem curta de não encontrado.
  - A mensagem é texto/JSON mínimo, sem página HTML.

### Secondary Persona: Operador (Admin)

- **Quem:** o próprio autor, operando o serviço via CLI admin.
- **Objetivos:** emitir, revogar, rotacionar e reemitir API keys; moderar abuso (listar links de um usuário, buscar link por code, deletar e restaurar links).

### Jobs-to-Be-Done

- **Dono:** "Quando preciso compartilhar uma URL longa por tempo limitado, quero gerar um link curto com validade, para controlar por quanto tempo ele funciona e saber se foi usado."
- **Visitante:** "Quando clico num link curto, quero chegar ao destino rápido."
- **Operador:** "Quando um usuário abusa do serviço, quero tirar os links dele do ar e bloquear o acesso, sem perder dados."

---

## 4. Strategic Context

### Business Goals

- **Estudo:** exercitar geração de IDs, cache-aside, fallback, invalidação imediata entre instâncias, processamento async com drenagem, rate limit distribuído, soft delete e ownership.
- **Portfólio:** repositório público com README, diagramas e uma seção de trade-off por decisão (ver Seção 6).

### Market Opportunity

- Não se aplica (projeto pessoal, sem meta comercial).

### Competitive Landscape

- Referências: bit.ly, TinyURL, Rebrandly. Servem como benchmark de funcionalidade, não como concorrentes.

### Why Now?

- Decisão do autor de investir em estudo de system design agora; projeto começa do zero (diretório vazio).

---

## 5. Solution Overview

### Solution Description

API REST em Go com três superfícies:

1. **Redirect público** (`GET /{code}`): visitante é redirecionado ao destino.
2. **API do dono** (autenticada por API key): criar, listar, ver, atualizar expiração, deletar e restaurar os próprios links.
3. **CLI admin**: gerenciar usuários/keys e moderar links.

### Key Features

**Criação de link**
- Code curto aleatório (base62, 7 caracteres). Um code nunca é reutilizado, nem depois de deletado.
- Aceita só URLs `http` e `https`.
- Rejeita URL cujo host é o host do próprio shortener (sem diferenciar maiúsculas/minúsculas, em qualquer porta). Links de outros encurtadores são aceitos.
- Mesma URL encurtada duas vezes pelo mesmo dono gera **novo code** (cada link tem validade e contador próprios).
- Expiração padrão: **7 dias**.
- Dono pode definir outra expiração, com regras:
  - `expires_at` tem de ser **pelo menos 1 minuto no futuro**;
  - teto **inclusivo**: `expires_at ≤ created_at + 30 dias`.
- Link é considerado expirado quando `agora ≥ expires_at`.

**Redirect**
- Ordem de avaliação (o primeiro que casar vence):
  1. Inexistente, deletado (pelo dono ou pelo admin) ou de dono com key revogada → `404 Not Found`.
  2. Expirado → `410 Gone`.
  3. Ativo → `302 Found` para o destino.
- `404` e `410` respondem com mensagem curta em texto/JSON (sem página HTML).
- Mudanças valem **imediatamente**: depois de delete, restauração, mudança de `expires_at`, revogação ou reemissão de key, a próxima requisição de qualquer instância já reflete o novo estado.
- **Redis indisponível:** redirect consulta direto o Postgres. Garantia: status correto; não há meta de latência nesse modo.
- **Postgres indisponível:** link presente no cache continua redirecionando; link fora do cache recebe **erro temporário (`503`)** — nunca um `404` falso.

**Contador de cliques**
- Conta só visitas que receberam redirect `302`. `404`, `410`, `503` e requisições barradas por rate limit não contam.
- Registra `click_count` e `last_clicked_at`.
- Um clique aparece no `click_count` consultado pelo dono em **até 1 minuto** em operação normal.
- Contagem é **aproximada**:
  - em desligamento normal (graceful shutdown), nenhuma contagem pendente se perde;
  - em crash, as contagens ainda não gravadas podem se perder (sem garantia de quantidade);
  - sob sobrecarga (ou Postgres lento), **o redirect rápido tem prioridade**: contagens excedentes podem ser descartadas.

**Consulta de links (dono)**
- Listagem e detalhe retornam: code, short_url, original_url, created_at, expires_at, click_count, last_clicked_at e status (`active`, `expired`, `deleted`).
- Status calculado: `deleted` vence `expired`.
- Link deletado pelo admin aparece para o dono como `deleted`, igual aos outros (sem indicação de moderação).
- Listagem esconde deletados por padrão; o filtro de deletados retorna **só** os deletados.

**Atualização (dono)**
- Dono altera **só `expires_at`**. Destino (`original_url`) é imutável.
- Novo `expires_at` segue as mesmas regras da criação (≥ 1 min no futuro, ≤ `created_at` + 30d). Pode estender ou encurtar.
- Link **expirado não pode ser reativado**.
- Link **deletado não aceita update** (só restauração).

**Delete e restauração (dono)**
- Delete é soft: o link sai do ar e os dados ficam para sempre.
- Dono pode **restaurar** um link que ele mesmo deletou, **a qualquer momento**. Se o link já passou de `expires_at`, volta como expirado (`410`).
- Restaurar link que não está deletado → **erro** claro.
- Link deletado pelo admin **não pode** ser restaurado pelo dono.

**CLI admin**
- Usuário é identificado por um **ID gerado pelo sistema** na criação.
- Criar usuário: retorna ID e API key. A key é mostrada **uma única vez** (o sistema guarda só o hash).
- Revogar key: usuário perde acesso à API **e todos os links dele passam a responder `404`**, imediatamente.
- Rotacionar key: key antiga fica inválida na hora; nova key é entregue. **Rotação de usuário revogado é recusada** (exige reemissão explícita).
- Reemitir key para usuário revogado: usuário volta a ter acesso e os links dele (não expirados, não deletados) voltam a redirecionar.
- Moderação:
  - listar links de um usuário (por ID) e buscar link por code;
  - deletar link (moderação), **inclusive link que o dono já tinha deletado** — nesse caso, o delete passa a ser do admin e o dono perde o direito de restaurar;
  - restaurar link deletado pelo admin.

**Rate limit**
- Escopos:
  - criação de links: limite por API key; **toda tentativa conta**, inclusive as rejeitadas por validação;
  - redirect: limite por IP do visitante;
  - **tentativas com API key inválida ou ausente**: limite por IP (contra brute-force).
- Demais endpoints do dono (listar, ver, atualizar, deletar, restaurar) não têm rate limit nesta versão.
- Vale para todas as instâncias (distribuído).
- Algoritmo: **token bucket** (permite pico controlado e separa tamanho do pico da taxa média). Capacidade e taxa de recarga configuráveis por variável de ambiente, separadas por escopo.
- Requisição acima do limite recebe erro de limite excedido com indicação de quando tentar de novo.
- **Redis indisponível:** as requisições passam (fail open). Quando o Redis volta, o limite volta a ser aplicado.

### Decisões técnicas já tomadas pelo autor (restrições)

Registradas como restrições, não como abertura para discussão:

- Linguagem: Go. Banco: Postgres. Cache e rate limit: Redis (cache-aside no redirect).
- Auth: API key no header `Authorization: Bearer`; banco guarda só o hash.
- Contador: handler envia o code para um channel bufferizado; worker pool agrega e grava em lote; graceful shutdown drena o channel.
- Rate limit: token bucket no Redis.
- Sem remoção física de dados; sem workers de purge/expire.
- Ambiente desta versão: local via docker compose, com **2+ instâncias da API atrás de um proxy**.

### User Flows

```mermaid
sequenceDiagram
    autonumber
    actor Admin
    actor Dono
    actor Visitante
    participant API as URL Shortener

    Admin->>API: CLI: criar usuário
    API-->>Admin: ID + API key (mostrada uma vez)
    Admin-->>Dono: entrega API key
    Dono->>API: criar link (URL, expiração opcional)
    API-->>Dono: code + short_url (expira em 7d por padrão)
    Visitante->>API: GET /{code}
    alt inexistente / deletado / dono revogado
        API-->>Visitante: 404 (mensagem curta)
    else expirado
        API-->>Visitante: 410 (mensagem curta)
    else ativo
        API-->>Visitante: 302 → destino (conta clique)
    end
    Dono->>API: listar / ver links
    API-->>Dono: links com click_count, last_clicked_at, status
    Dono->>API: deletar link
    Dono->>API: restaurar link
```

```mermaid
stateDiagram-v2
    [*] --> active: criar
    active --> expired: agora ≥ expires_at
    active --> active: dono altera expires_at (≥ agora+1min, ≤ created_at+30d)
    active --> deleted_owner: dono deleta
    active --> deleted_admin: admin deleta
    expired --> deleted_owner: dono deleta
    expired --> deleted_admin: admin deleta
    deleted_owner --> deleted_admin: admin modera (assume o delete)
    deleted_owner --> active: dono restaura (antes de expires_at)
    deleted_owner --> expired: dono restaura (após expires_at)
    deleted_admin --> active: admin restaura (antes de expires_at)
    deleted_admin --> expired: admin restaura (após expires_at)
```

> Revogação de key é ortogonal ao estado do link: enquanto o dono está revogado, **todos** os links dele respondem `404` (regra 1 da ordem de avaliação vence `410`); ao reemitir key, voltam ao comportamento normal.

---

## 6. Success Metrics

### Primary Metric (obrigatória)

- **Latência do redirect:** p99 < **100ms** sob **5.000 req/s**, medido por load test em ambiente local (docker compose, 2+ instâncias).
- **Condições do teste:**
  - rate limit **ligado**, com limites realistas, e tráfego simulando **muitos visitantes distintos** (IPs);
  - respostas `429` **não** contam como sucesso;
  - taxa de respostas com erro ou fora do esperado **< 0,1%**;
  - cache em **mistura realista** (maioria hit, parte miss — ex.: ~90% hit).
- O projeto só está concluído quando esta meta for atingida. O README registra o hardware usado.
- 🔧 **Technical detail (deferred):** ferramenta de load test, duração do teste, distribuição dos codes e como simular IPs distintos atrás do proxy.

### Secondary Metrics

- **Cobertura de testes:** ≥ **100%** de statement coverage em Go. 🔧 **Technical detail (deferred):** conjunto de pacotes incluídos e se testes de integração entram na conta.
- **Correção do redirect:** todos os casos da matriz abaixo retornam o status esperado.
  - Estados: ativo, expirado, deletado pelo dono, deletado pelo admin, restaurado-ativo, restaurado-expirado, dono revogado, dono reemitido, inexistente.
  - Caminhos: cache hit, cache miss, Redis indisponível, Postgres indisponível.
  - Inclui: mudança de estado é vista **na requisição seguinte**, em qualquer instância.
- **Contador em operação normal:** após N redirects `302` sem crash e sem sobrecarga, `click_count = N` em até 1 minuto.
- **Rate limit:** com Redis disponível, requisições acima do limite configurado são bloqueadas em 100% dos casos, somando o tráfego de todas as instâncias.
- **Repo público documentado:** README contém diagrama de arquitetura, diagrama de estados do link e uma seção de trade-off para cada item: cache, fallback, invalidação, contador async, token bucket, soft delete e fail open.

### Guardrail Metrics

- **Redis indisponível:** redirect responde com o status correto (sem meta de latência).
- **Rate limit fail open:** com Redis indisponível, nenhuma requisição recebe erro de rate limit; quando o Redis volta, o limite volta a ser aplicado.
- **Postgres indisponível:** nenhum `404` falso; links fora do cache recebem `503`.
- **Contador em desligamento normal:** zero contagens perdidas após graceful shutdown.

---

## 7. User Stories & Requirements

### Epic Hypothesis

Acreditamos que uma API de encurtamento com expiração, contador, ownership, cache com fallback, invalidação imediata e rate limit distribuído vai **demonstrar domínio prático de system design** para o autor e para revisores de portfólio. Mediremos pelo load test (p99 < 100ms a 5.000 req/s, erro < 0,1%), cobertura ≥ 100%, matriz de status do redirect 100% correta e README documentado.

### User Stories (breakdown do épico)

1. **Admin gerencia usuários e API keys** — criar usuário (ID gerado, key mostrada uma vez), revogar, rotacionar (key antiga inválida na hora; recusada para revogado), reemitir para revogado.
2. **Dono cria link curto** — validação http/https, bloqueio de auto-referência por host, expiração padrão 7d / mín 1 min / máx 30d inclusivo, code único nunca reutilizado.
3. **Visitante é redirecionado** — ordem `404` > `410` > `302`, mensagem curta, mudanças imediatas, Redis fora → Postgres, Postgres fora → cache ou `503`.
4. **Sistema conta cliques** — só `302` conta, `click_count` + `last_clicked_at`, visível em até 1 min, drenagem no shutdown, prioridade do redirect sob sobrecarga.
5. **Dono lista e consulta links** — campos, status calculado (`deleted` vence `expired`), deletados escondidos por padrão, filtro retorna só deletados.
6. **Dono altera expiração** — só `expires_at`, regras de limite; rejeita expirado e deletado.
7. **Dono deleta e restaura link** — soft delete, restauração a qualquer momento, volta expirado se já passou do prazo, erro se não está deletado; não restaura delete do admin.
8. **Admin modera links** — listar por ID de usuário, buscar por code, deletar (inclusive assumir delete do dono), restaurar.
9. **Sistema aplica rate limit** — token bucket, criação por key (toda tentativa), redirect por IP, auth inválida por IP, configurável por env, fail open com retomada.

### Regras de negócio e edge cases

- Dono só vê e gerencia **os próprios links**. Acesso a link de outro dono responde como inexistente. 🔧 **Technical detail (deferred):** status exato da resposta.
- Code colide com code existente (inclusive deletado) → sistema gera outro; nunca reutiliza.
- `expires_at` com menos de 1 min no futuro, acima de `created_at` + 30d, ou em formato inválido → criação/atualização rejeitada com mensagem clara.
- URL com esquema diferente de http/https (`javascript:`, `ftp:`, `data:` …) → rejeitada.
- URL cujo host é o do próprio shortener (qualquer caixa, qualquer porta) → rejeitada. 🔧 **Technical detail (deferred):** como o sistema conhece o próprio host; tamanho máximo de URL; tratamento de URL malformada (sem host, com espaços).
- Atualizar link expirado → rejeitado (não reativa).
- Atualizar link deletado → rejeitado (restaurar primeiro).
- Restaurar link que não está deletado → erro.
- Dono tenta restaurar link deletado pelo admin → rejeitado.
- Delete de link já deletado pelo mesmo ator. 🔧 **Technical detail (deferred):** resposta exata.
- Dono revogado tenta usar API → acesso negado; todos os links dele respondem `404` ao visitante.
- Key rotacionada: chamada com key antiga → acesso negado imediatamente.
- Rotacionar key de usuário revogado → recusado.
- Revogar usuário já revogado; reemitir key de usuário não revogado. 🔧 **Technical detail (deferred):** resposta exata do CLI.
- Visita acima do rate limit → erro de limite com indicação de quando tentar de novo; não conta clique.
- Requisição com key inválida/ausente acima do limite por IP → erro de limite.
- Redis indisponível → redirect consulta o banco; rate limit deixa passar.
- Postgres indisponível → cache serve o que tiver; resto `503`.
- Listagem de muitos links. 🔧 **Technical detail (deferred):** paginação.

---

## 8. Out of Scope

- **Alias customizado** (code escolhido pelo dono).
- **Alterar destino (`original_url`)** — destino é imutável para evitar troca de destino em link já divulgado.
- **Página HTML para o visitante** — `404`/`410` respondem só com mensagem curta.
- **Verificação de destino malicioso** (blocklist, safe browsing) — o serviço não checa reputação do destino; abuso é tratado de forma reativa pela moderação do admin.
- **Bloqueio de links de outros encurtadores** — só o host do próprio shortener é bloqueado.
- **Rate limit nos demais endpoints do dono** (listar, ver, atualizar, deletar, restaurar).
- **Analytics detalhado** (referer, user agent, geolocalização) — só contador e último clique.
- **Remoção física de dados / workers de purge e expire** — dados ficam para sempre.
- **Signup público** — keys só via CLI admin.
- **Interface web e CLI de cliente** — só API REST.
- **Deploy público** — fica para depois; esta versão roda local (docker compose).
- **Reativação de link expirado.**
- **Indicação de moderação para o dono** — link deletado pelo admin aparece como `deleted`.

---

## 9. Dependencies & Risks

### Dependencies

- Postgres, Redis, proxy e 2+ instâncias da API disponíveis localmente (docker compose).
- Ferramenta de load test que simule muitos IPs distintos. 🔧 **Technical detail (deferred):** qual ferramenta.

### Risks & Mitigations

- **Risco:** meta obrigatória de 5.000 req/s com p99 < 100ms não ser atingível numa máquina local com app, proxy, Postgres e Redis no mesmo host.
  - **Mitigação:** medir cedo com load test; iterar até atingir; registrar no README o hardware e os gargalos encontrados.
- **Risco:** rate limit por IP bloquear muitos visitantes atrás do mesmo NAT (ex.: rede corporativa).
  - **Mitigação:** token bucket permite pico; limites configuráveis por env.
- **Risco:** um único Redis fora remove ao mesmo tempo o cache e o rate limit, e todo o tráfego sem limite cai no Postgres.
  - **Mitigação:** aceito conscientemente (prioriza disponibilidade; garantia nesse modo é só status correto). Registrar o evento para observação. 🔧 **Technical detail (deferred):** como registrar/alertar.
- **Risco:** cache servir estado antigo (link deletado, expirado, com expiração encurtada ou de dono revogado).
  - **Mitigação:** requisito é invalidação **imediata** em todas as instâncias. 🔧 **Technical detail (deferred):** estratégia de invalidação (inclusive revogação, que afeta muitos links de uma vez).
- **Risco:** contador perder contagens em crash ou sob sobrecarga.
  - **Mitigação:** aceito (contagem aproximada; redirect tem prioridade); graceful shutdown drena.
- **Risco:** com proxy na frente, o IP visto pela API ser o do proxy, quebrando o rate limit por IP.
  - **Mitigação:** 🔧 **Technical detail (deferred):** como identificar o IP real do visitante.
- **Risco:** o serviço funciona como open redirector para quem tem key (phishing/malware).
  - **Mitigação:** aceito para esta versão; moderação reativa do admin.

---

## 10. Open Questions

- Nenhuma 🔵 Open Question de produto em aberto (todas resolvidas na entrevista de PRD e na rodada de review).
- Itens 🔧 **Technical detail (deferred)** ficam para a etapa de planejamento técnico (implementation-planning):
  - ferramenta, duração e perfil do load test; simulação de IPs distintos;
  - conjunto de pacotes da cobertura;
  - status exato para link de outro dono, delete repetido e respostas de erro do CLI;
  - como o sistema conhece o próprio host; tamanho máximo e parsing de URL;
  - paginação da listagem;
  - estratégia de invalidação imediata do cache;
  - registro/alerta de fail open;
  - IP real atrás do proxy.

---

## Questions & Answers

Perguntas feitas via `interview` durante a entrevista de PRD (Step 2) e a rodada de review (Step 4), em ordem.

### Entrevista de PRD — rodada 1

- **Q:** Métrica de sucesso: além do "pronto" do intent, o que define sucesso deste projeto de estudo/portfólio?
  **A:** Meta de latência, cobertura de testes e repo público documentado.
- **Q:** Onde o projeto vai rodar?
  **A:** Local agora; deploy público depois (fora do escopo desta versão).
- **Q:** Validação de URL na criação: quais regras valem?
  **A:** Só http/https e bloquear auto-referência.
- **Q:** O mesmo dono encurta a mesma URL duas vezes. O que acontece?
  **A:** Gera novo code.
- **Q:** Atualização de link: quais campos o dono pode mudar?
  **A:** Só `expires_at`.
- **Q:** Link expirado pode voltar a ficar ativo quando o dono estende `expires_at`?
  **A:** Não.
- **Q:** Link deletado (soft delete) pode ser restaurado?
  **A:** Sim, pelo dono.
- **Q:** Admin revoga a key de um usuário. Os links desse usuário continuam redirecionando?
  **A:** Não, param.
- **Q:** O admin pode ver ou gerenciar links de qualquer usuário?
  **A:** Sim, ver e deletar.
- **Q:** Precisão do contador de cliques: o que é aceitável?
  **A:** Perda em crash é ok.
- **Q:** Quais visitas contam como clique?
  **A:** Só redirect 302.

### Entrevista de PRD — rodada 2

- **Q:** Meta de latência do redirect: qual valor de p99 vale como sucesso?
  **A:** p99 < 100ms.
- **Q:** Cobertura de testes: qual mínimo vale como sucesso?
  **A:** 100%.
- **Q:** Teto de 30 dias da expiração conta a partir de quê?
  **A:** `created_at`.
- **Q:** Dono pode encurtar a expiração?
  **A:** Sim, desde que no futuro.
- **Q:** Key revogada: o que o visitante recebe ao acessar os links?
  **A:** 404 Not Found.
- **Q:** Depois de revogar, o admin pode reativar o usuário (nova key) e os links voltam a funcionar?
  **A:** Sim, nova key reativa.
- **Q:** Dono restaura link deletado. Quais regras valem?
  **A:** A qualquer momento; se já passou de `expires_at`, volta como expirado (410).
- **Q:** Admin deletou link por moderação. O dono pode restaurar?
  **A:** Não.

### Entrevista de PRD — rodada 3

- **Q:** Admin pode restaurar link deletado por moderação via CLI?
  **A:** Sim.
- **Q:** Admin lista links via CLI. Qual o escopo?
  **A:** Filtro por usuário (ou busca por code).
- **Q:** Admin rotaciona a key. O que acontece com a key antiga?
  **A:** Inválida na hora.
- **Q:** Dono pode alterar `expires_at` de um link deletado?
  **A:** Não.
- **Q:** Meta p99 < 100ms: sob qual carga o load test valida?
  **A:** 5.000 req/s.
- **Q:** Qual algoritmo de rate limit usar (fixed window, sliding window log, sliding window counter, token bucket)?
  **A:** Token bucket.
- **Q:** O resumo das decisões está correto para escrever o PRD?
  **A:** Sim.

### Rodada de review (Step 4)

- **Q:** Visitante abre link expirado ou inexistente. O que vê no corpo da resposta?
  **A:** Texto/JSON mínimo.
- **Q:** Link em duas condições ao mesmo tempo. Qual status vence?
  **A:** 404 > 410 > 302.
- **Q:** Postgres indisponível. O que o redirect faz?
  **A:** Serve do cache; senão 503.
- **Q:** Depois de delete, revogação ou expiração encurtada, por quanto tempo o visitante ainda pode ser redirecionado?
  **A:** Imediato.
- **Q:** Redis fora (sem cache e sem rate limit): o que o redirect garante?
  **A:** Só status correto, sem meta de latência.
- **Q:** Load test: como fica o rate limit por IP?
  **A:** Ligado, simulando muitos IPs; 429 não conta como sucesso.
- **Q:** Taxa máxima de erro no load test?
  **A:** < 0,1%.
- **Q:** Qual cenário de cache o load test mede?
  **A:** Mistura realista (~90% hit).
- **Q:** Se o load test não atingir a meta, o que vale?
  **A:** Meta obrigatória.
- **Q:** Sob carga alta: redirect rápido ou contador sem perda?
  **A:** Redirect rápido.
- **Q:** Em quanto tempo um clique aparece no `click_count`?
  **A:** Até 1 minuto.
- **Q:** Quantas instâncias da API o docker compose sobe?
  **A:** 2+ atrás de proxy.
- **Q:** Admin pode assumir o delete de um link já deletado pelo dono?
  **A:** Sim.
- **Q:** Link deletado pelo admin aparece como para o dono?
  **A:** Igual `deleted`.
- **Q:** Admin tenta rotacionar a key de usuário revogado. O que acontece?
  **A:** Recusa.
- **Q:** Como um usuário é identificado no CLI admin?
  **A:** ID gerado.
- **Q:** Alcance da regra de auto-referência?
  **A:** Host exato (qualquer caixa, qualquer porta); outros encurtadores aceitos.
- **Q:** Destinos maliciosos (phishing/malware)?
  **A:** Fora do escopo; moderação reativa.
- **Q:** Rate limit além de criação e redirect?
  **A:** Também tentativas com key inválida/ausente por IP; demais endpoints sem limite.
- **Q:** Restaurar link que não está deletado?
  **A:** Erro.
- **Q:** Limites da expiração?
  **A:** Com vida mínima de 1 minuto; teto inclusivo; expira quando agora ≥ `expires_at`.
- **Q:** Tentativa de criação rejeitada gasta cota do rate limit?
  **A:** Sim, toda tentativa.
- **Q:** Filtro de deletados retorna o quê?
  **A:** Só deletados.
- **Q:** Link deletado e expirado: qual status na listagem?
  **A:** `deleted`.
