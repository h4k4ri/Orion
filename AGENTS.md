# AGENTS.md — Regras obrigatórias de codificação (Orion)

Estas regras são obrigatórias para qualquer agente ou pessoa que altere código
neste repositório. Elas complementam `CONTRIBUTING.md`, `README.md` e os
contratos/documentos em `docs/`. Em caso de conflito, prevalecem os contratos
públicos, a segurança e o ADR-001.

Palavras-chave: **DEVE** = obrigatório; **NÃO DEVE** = proibido; **PODE** =
permitido apenas com justificativa explícita na mudança.

---

## 1. Arquitetura limpa (DEVE)

### 1.1 Regra de dependências

O código segue portas e adaptadores. Dependências apontam sempre para dentro.

```text
cmd/ e composition root (kernel)
        ↓
adapters de entrada (HTTP, gRPC, CLI, consumers)
        ↓
application/services (casos de uso)
        ↓
domain (regras e tipos de negócio) + ports (interfaces)
        ↑
adapters de saída (PostgreSQL, NATS, gRPC clients, plugins, filesystem)
```

- **DEVE** manter `domain` puro: sem HTTP, SQL, gRPC, NATS, filesystem, logger
  ou tipos de transporte/infraestrutura. `core/domain` e
  `services/*/internal/domain` só podem importar a biblioteca padrão e tipos
  do próprio domínio.
- **DEVE** declarar interfaces em `ports` (ou no pacote consumidor), pequenas e
  orientadas ao caso de uso. NÃO DEVE criar interface no pacote da
  implementação só para "mockar" ou por simetria.
- **DEVE** manter casos de uso em `internal/application`, `core/services/*` ou
  `core/runtime`: orquestração, transações, idempotência, autorização/tenant e
  regras de estado pertencem a essa camada.
- **DEVE** manter adapters burros: HTTP/CLI apenas decodificam, validam a
  borda, mapeiam DTOs, chamam application/services e serializam a resposta;
  repositórios apenas persistem/consultam; clients apenas transportam.
- **NÃO DEVE** colocar regra de negócio em handler HTTP, comando CLI, SQL,
  trigger de banco, plugin client ou DTO.
- **NÃO DEVE** vazar tipos de transporte/banco (structs de request/response
  HTTP, linhas SQL, mensagens protobuf) para `domain` ou para assinaturas de
  `ports`. Faça mapeamento explícito na borda.
- **NÃO DEVE** importar adapter concreto, `kernel`, `cmd` ou transporte a
  partir de `domain`, `ports`, `application` ou `services`. O composition root
  (`cmd/`, `services/*/internal/kernel`) é o único lugar que conhece e liga
  todas as implementações.
- **NÃO DEVE** usar estado global mutável, singleton ou service locator.
  Dependências entram por construtor (injeção explícita); funções e métodos de
  I/O recebem `context.Context` como primeiro parâmetro.
- **DEVE** tratar erros na camada que entende o significado: envolva com `%w`
  ou erro tipado/sentinela; não compare strings de erro quando existe
  sentinela; não faça `panic` em código de produção; não engula erros.
- **DEVE** manter `sdk/client` independente do SDK de plugin e sem dependência
  do servidor; `sdk/go` implementa o protocolo de plugin, não regras de um
  plugin específico.
- **DEVE** preservar o ADR-001: o core não conhece backend, nuvem ou provedor
  específico. Capacidade nova entra por contrato + plugin + manifesto.

### 1.2 Limites de consistência

- Autorização, tenant (`TenantID`/`ProjectID`), idempotência, máquinas de
  estado e transações pertencem ao caso de uso/serviço, nunca só ao handler.
- Toda operação de I/O usa `context.Context`; goroutines não usam contexto de
  request que será cancelado após a resposta (`context.WithoutCancel` quando a
  operação precisa sobreviver ao handler).
- Migrações são append-only e compatíveis; nunca altere migração já aplicada.
  Nunca faça alteração destrutiva de dados sem aprovação explícita.
- Mudança na API v12 DEVE ser aditiva/compatível salvo instrução explícita;
  atualize handlers, Client SDK, testes e documentação no mesmo lote.
- Mudança em `.proto` DEVE regenerar e versionar os arquivos gerados
  correspondentes.

---

## 2. Comentários e documentação de código (rígido)

**Regra padrão: NÃO escreva comentários.** O código deve ser autoexplicativo
por nomes claros, funções pequenas e tipos bem definidos.

### Permitido (somente quando necessário)

- Doc comment curto e obrigatório em símbolo exportado de API pública (Go:
  começa com o nome do símbolo, uma ou duas frases; Rust: `///` apenas na API
  pública), explicando contrato, efeito colateral ou garantia — não reescreva
  a assinatura.
- Comentário que explica **por que** algo não óbvio é feito assim: invariante
  de concorrência, ordem obrigatória de chamadas, limitação externa, decisão de
  segurança, compatibilidade com contrato/RFC/ADR.
- Referência pontual a RFC/ADR/contrato oficial quando a regra não é dedutível
  do código.
- `TODO(name): ...` somente com dono e issue/plano rastreável; nunca `TODO`
  genérico ou `FIXME` esquecido.
- Em testes: somente comentário de setup não óbvio ou referência ao cenário.

### Proibido

- Comentar o que o código já diz ("incrementa contador", "valida request",
  "retorna erro", "abre conexão").
- Comentários óbvios, redundantes, decorativos ou banners/separadores novos.
- Código comentado, rascunhos, debug comentado ou trechos "temporários".
- Comentário desatualizado ou que contradiz o código. Se tocar no trecho,
  corrija ou remova o comentário no mesmo lote.
- Comentário compensando nome ruim ou função grande: renomeie/quebre a função.
- Doc comment gigante narrando implementação linha a linha.
- Comentários em português no código-fonte; código e comentários técnicos em
  **inglês**. Documentação em `docs/` pode seguir o idioma do documento.

Ao alterar um arquivo, não faça "limpeza" massiva de comentários alheios fora
do escopo; apenas não adicione ruído e mantenha os comentários do trecho
tocado corretos.

---

## 3. Sempre nas últimas versões estáveis (DEVE)

O repositório assume **última versão estável** para tudo: linguagens, toolchains,
bibliotecas, base images, ferramentas, ações de CI, snapshots de contratos e
Discovery/proto, PostgreSQL/NATS e dependências de frontend.

- **DEVE** verificar a versão estável mais recente na fonte oficial ou no
  gerenciador de pacotes antes de adicionar/atualizar dependência. NÃO invente
  versão; NÃO copie versão antiga de exemplo.
- **DEVE** preferir a biblioteca padrão e recursos nativos antes de adicionar
  dependência externa. Quando adicionar, use a última versão estável compatível
  e mantenha o lockfile (`go.sum`, `Cargo.lock`, `package-lock.json`/`pnpm-lock`
  etc.) no mesmo commit.
- **NÃO DEVE** introduzir versão EOL, deprecada ou com vulnerabilidade
  conhecida. Atualize correções de segurança imediatamente.
- **NÃO DEVE** usar beta/alpha ou outra pré-release sem necessidade explícita
  e justificativa registrada na mudança. Release candidates (`-rc`) são
  permitidos pelo gate de release (seção 8).
- **DEVE** atualizar `go.mod`/`go.work`/toolchain directive para a última
  versão estável de Go suportada; `Cargo.toml`/toolchain Rust para a última
  estável (edition mais recente quando o workspace migrar, sem misturar
  editions no mesmo lote); Node/gerenciador de pacotes/frontend para a última
  estável ou LTS exigida; imagens Docker para tags de versão estável atuais
  (NÃO use `latest` flutuante em artefato versionado; fixe versão explícita e
  atualize deliberadamente); GitHub Actions para as versões estáveis atuais
  (fixe por SHA quando disponível).
- **DEVE** atualizar em conjunto README/CONTRIBUTING/Makefile/CI/compose quando
  uma versão de toolchain ou imagem mudar.
- **DEVE** rodar a atualização de dependências do ecossistema tocado
  (`go list -m -u all`, `go get`/`go mod tidy` nos módulos afetados;
  `cargo update`/`cargo outdated`; gerenciador de pacotes do frontend) e
  validar com a suíte de testes. Upgrade que quebra teste NÃO DEVE ser deixado
  pela metade: corrija o código ou registre o bloqueio concreto; não faça
  downgrade silencioso.
- **DEVE** atualizar documentos de Discovery/contratos/specs fixados para a
  revisão estável mais recente quando o lote tocar nessa área, seguindo os
  scripts do repositório.
- Atualização de versão só é considerada concluída com lockfiles, testes e
  documentação coerentes no mesmo lote.

---

## 4. Estilo por linguagem

### Go

- `gofmt` obrigatório; `go vet ./...` deve passar sem saída.
- Pacotes pequenos e coesos; nomes sem stutter; early returns; sem `init()`
  com efeito colateral; sem variáveis globais mutáveis; sem `panic` em
  produção; sem `_ = err` para esconder erro.
- Interfaces pequenas definidas no consumidor; aceite interfaces, retorne
  structs quando fizer sentido; evite `any`/reflection sem necessidade.
- Envolva erros com contexto (`fmt.Errorf("...: %w", err)`) e preserve
  sentinelas/erros tipados.
- Testes determinísticos, paralelizáveis quando seguro, sem `time.Sleep`
  arbitrário; cobrir sucesso, erro, limites, idempotência e isolamento de
  tenant quando aplicável.

### Rust

- `cargo fmt --all -- --check` e
  `cargo clippy --workspace --all-targets -- -D warnings` devem passar.
- Sem `unwrap`/`expect`/`panic!` em código de produção (permitido em testes);
  propague erros com `?` ou trate explicitamente.
- `unsafe` só com justificativa de segurança documentada e teste.
- Logs operacionais via `tracing`, nunca `println!`/`dbg!`.
- Concorrência e ownership explícitos; não bloqueie runtime async sem
  necessidade.

### SQL/PostgreSQL e mensageria

- Queries parametrizadas; nunca concatene entrada em SQL.
- Regras de negócio ficam no serviço, não em trigger/view.
- Toda migração nova tem nome/ordem, é compatível e inclui índice/constraint
  quando necessário; não reescreva migração existente.
- Operações assíncronas/idempotentes devem respeitar outbox, dedup e chaves de
  idempotência já existentes.

### Frontend/JS/TS

- Use padrão atual da linguagem (ESM, sintaxe e APIs modernas suportadas pelo
  toolchain vigente), sem polyfill/dependência legada sem necessidade.
- TypeScript estrito quando aplicável; sem `any` implícito; sem dependência
  duplicada; mantenha lockfile e build verificáveis.

---

## 5. Testes e validação (obrigatório antes de concluir)

- NÃO declare sucesso sem executar o comando e ver o resultado. Relate comandos
  e números reais.
- NÃO remova, comente, pule ou enfraqueça teste existente para fazer passar.
  Comportamento novo/corrigido exige teste novo ou ajuste justificado.
- Valide o módulo/área afetada durante o trabalho e, antes de encerrar o lote,
  os gates aplicáveis:
  - Go (módulos afetados e, para lote amplo, os principais): `go test ./...`,
    `go vet ./...`, `gofmt -l .` vazio;
  - SDK/Client: `cd sdk/client && go test ./...`; `cd sdk/go && go test ./...`;
  - Rust: `cargo fmt --all -- --check`,
    `cargo clippy --workspace --all-targets -- -D warnings`,
    `cargo test --workspace`;
  - raiz quando aplicável: `go test ./...` e `make check`;
  - documentação com links alterados: verificar links relativos/caminhos.
- Testes de integração/tenant/idempotência/erro devem usar os padrões já
  existentes (`handler_v12_test.go`, `integration_v12_test.go`).
- Se um gate não puder rodar no ambiente, registre o motivo concreto e o que
  foi validado em substituição; nunca invente resultado.

---

## 6. Gate de testes primeiro e cobertura mínima (bloqueante)

### 6.1 Test-first obrigatório

- Antes de implementar qualquer feature, correção de bug ou mudança de
  comportamento, escreva primeiro o(s) teste(s) que descrevem o comportamento
  esperado e **execute-os vendo falhar** (red).
- Só então implemente o mínimo necessário para passar (green) e refatore
  mantendo os testes verdes (refactor).
- Nenhuma feature/correção entra sem teste novo que a exercite; NÃO comece pelo
  código de produção "para testar depois".
- Cubra, conforme o caso: sucesso, erro, limites/bordas, idempotência,
  isolamento de tenant, concorrência/race, timeout/cancelamento, segurança e
  cleanup.
- Prefira testes reais de integração/E2E para fluxos entre serviços, plugins,
  banco e agents; não substitua o comportamento real por mocks que escondem o
  contrato.
- NÃO crie teste vazio, sem asserção ou que apenas executa código sem verificar
  resultado; NÃO remova, comente, pule ou enfraqueça teste existente para
  "fazer passar".

### 6.2 Cobertura mínima de 80%

- A cobertura mínima obrigatória é **80%** de statements (Go) / linhas (Rust)
  em **todo módulo e todo pacote Go com código executável** e no **workspace
  Rust** (e em cada crate alterado). Não existe exceção para `cmd/`, handlers
  ou adapters.
- Exclua do denominador apenas código **gerado** explicitamente (`gen/`,
  `generated/`, `*.pb.go`, `*_grpc.pb.go`, `generated.rs`) e pacotes sem
  statements executáveis (ex.: pacote só de testes). NÃO exclua código escrito
  à mão para maquiar o número.
- O gate é executado por `make coverage-gate`
  (`python3 scripts/coverage-gate.py`), com threshold fixo em 80%; qualquer
  pacote/módulo abaixo de 80% ou falha de teste reprova o lote.
- Baseline conhecido em 2026-12-16: Go (módulos com testes) 13,7% e Rust 5,3%.
  A dívida existente deve ser reduzida de forma incremental, mas **nenhum
  código novo/alterado pode nascer abaixo de 80% no escopo tocado**, nenhum
  lote pode reduzir a cobertura e toda feature deve começar pelos testes.
- NÃO altere o threshold, use bypass (`--no-verify`/`--force`), ignore arquivos
  ou adicione testes artificiais para passar no gate.

---

## 7. Gate de documentação (bloqueante)

Nenhum lote, PR ou entrega é considerado concluído enquanto algum documento
novo ou movido em `docs/` violar este gate:

- Todo documento versionado em `docs/` (exceto `docs/README.md` e templates em
  `docs/_templates/`) DEVE seguir
  `ORI-<EVENTO>-<NUMERO>-v<VERSAO>-<EE>-<TC>.md`, conforme definido em
  `docs/README.md`, com `EVENTO`, `EE` e `TC` nos vocabulários oficiais.
- O arquivo DEVE começar com o frontmatter YAML obrigatório (`id`, `evento`,
  `numero`, `versao`, `ee`, `tc`, `titulo`, `atualizado_em`, `substitui`,
  `substituido_por`) e o `id`/`evento`/`numero` DEVEM coincidir com o nome do
  arquivo.
- O `NUMERO` DEVE ser único por `EVENTO`, ter quatro dígitos e nunca ser
  reutilizado. Substituição cria novo número e registra `substitui` /
  `substituido_por`.
- O documento DEVE ser registrado no índice de `docs/README.md` (ID, título,
  versão, EE, TC e caminho) no mesmo lote.
- Links relativos DEVEM ser verificados e continuar válidos; mover/renomear
  documento exige atualizar todas as referências do repositório no mesmo lote.
- Documentos novos DEVEM partir do template
  `docs/_templates/ORI-TEMPLATE-0000-v0.1-EL-GOV.md`.
- `docs-site/` segue as rotas do Starlight e está fora desta regra de nomes de
  arquivo; ainda assim precisa de build verde quando alterado.

## 8. Gate de release (bloqueante)

Toda versão de release de software/artefato do Orion DEVE seguir este gate:

- Versionamento SemVer `MAJOR.MINOR.PATCH` e toda linha de release começa em
  **`0.0.1`**. É proibido começar em `0.0.0`, `0.1.0` ou `1.0.0` sem histórico
  anterior; a evolução posterior é incremental (`0.0.2`, `0.0.3`, ...).
- `PATCH` incrementa correções compatíveis; `MINOR` incrementa capacidades
  compatíveis; `MAJOR` incrementa mudanças incompatíveis. `1.0.0` só pode ser
  declarado quando o produto for formalmente declarado estável.
- Release candidates são permitidos com sufixo `-rc`: `0.0.1-rc`,
  `0.0.1-rc.1`, `0.0.1-rc.2`. O rc NÃO é release estável; a versão final remove
  o sufixo e usa o mesmo núcleo (`0.0.1`), somente após revalidação completa.
- A mesma versão DEVE estar consistente em manifests/lockfiles aplicáveis
  (`Cargo.toml`, `package.json`, etc.), tag Git e documentação de release; tags
  usam `v<VERSAO>` (ex.: `v0.0.1`, `v0.0.1-rc.1`).
- É proibido reutilizar, reescrever ou mover tag/versão já publicada; release
  novo exige nova versão.
- Antes de criar release: `CHANGELOG.md` DEVE ter entrada para a versão (ou rc),
  todos os gates aplicáveis (testes, `gofmt`/`go vet`, `cargo fmt`/`clippy`,
  documentação/links, build do docs-site/OpenAPI quando tocado) DEVEM estar
  verdes, e a árvore DEVE estar limpa sem artefatos/segredos não versionados.
- NÃO declare release concluída sem tag/artefato/versão realmente criados e
  validados; registre comandos e evidências. Não faça push de tag sem
  autorização explícita da tarefa atual.

---

## 9. Higiene de mudança

- Faça a menor mudança segura que atende ao escopo; não misture refatoração
  ampla com correção/feature.
- Preserve alterações locais alheias; não apague trabalho não relacionado.
- Nunca versione segredos, tokens, credenciais, chaves, dumps ou payloads
  sensíveis; nunca logue tokens/credenciais.
- Nunca versione artefatos gerados de build (`bin/`, `target/`, `dist/`,
  `tmp/`, caches); arquivos gerados de proto/contrato versionados pelo repo
  são exceção.
- Mudança de comportamento visível (API, CLI, config) atualiza
  `README.md`/`docs/` e `CHANGELOG.md` (`[Unreleased]`) no mesmo lote.
- Documentos novos ou movidos em `docs/` seguem o padrão e o índice de
  `docs/README.md` (`ORI-<EVENTO>-<NUMERO>-v<VERSAO>-<EE>-<TC>.md`).
- Commits atômicos e descritivos seguindo Conventional Commits quando a tarefa
  autorizar commit; nunca force push, reescreva histórico ou faça push sem
  autorização explícita da tarefa atual.

---

## 10. Checklist de conclusão

- [ ] Dependências apontam para dentro; nenhuma regra de negócio em
      handler/SQL/CLI; ports/adapters respeitados.
- [ ] Sem comentários redundantes/óbvios; doc comments só onde necessárias e
      em inglês; nenhum comentário desatualizado no trecho tocado.
- [ ] Versões novas/alteradas são as últimas estáveis e lockfiles/docs foram
      atualizados juntos.
- [ ] Gate de testes primeiro (seção 6.1): teste escrito e visto falhar antes da
      implementação; sem teste vazio/enfraquecido.
- [ ] Cobertura mínima de 80% (seção 6.2) no pacote/módulo/crate alterado e
      `make coverage-gate` executado com resultado real.
- [ ] Testes de sucesso/erro/limites/tenant/idempotência aplicáveis adicionados
      e passando; `gofmt`/`go vet`/`cargo fmt`/`clippy` aplicáveis verdes.
- [ ] Gate de documentação (seção 7): nomes `ORI-...`, frontmatter, índice,
      links e template em conformidade.
- [ ] Gate de release (seção 8): versão começa em `0.0.1`, evolução SemVer,
      `-rc` quando aplicável, tag/manifests/CHANGELOG consistentes e gates
      verdes.
- [ ] Sem segredos, artefatos ou mudanças não relacionadas.
- [ ] Documentação e `CHANGELOG.md` atualizados quando houve mudança visível.
