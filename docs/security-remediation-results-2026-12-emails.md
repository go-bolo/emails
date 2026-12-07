# Resultados da remediacao de seguranca: emails

Data: 2026-12-07. Repositorio: `github.com/go-bolo/emails` (`main`). Escopo: codigo, testes e documentacao deste modulo, em ambiente local. Nenhum deploy, acesso a producao ou alteracao em servicos externos foi realizado.

## Resultado por achado

| ID | Falha reproduzida antes da correcao | Protecao verificada depois da correcao | Status | Commit |
| --- | --- | --- | --- | --- |
| EM-01 (alta) | Lista de emails e lista, contagem e detalhe de templates eram legiveis sem permissao. | Os seis GETs de emails/templates exigem `find_email` ou `find_email-template`; testes de handlers autorizados e negados, mais seis rotas reais locais sem permissao retornando 403 sem registros nem contagem. | Corrigido no modulo | `6742c4e` |
| EM-02 (alta) | SMTP STARTTLS aceitava certificado nao confiavel mesmo em `GO_ENV=production`. | Certificados sem CA confiavel e certificados com hostname divergente sao rejeitados; envio completo para SMTP local com CA e hostname confiaveis funciona. Rejeicao de CA testada em producao e desenvolvimento. | Corrigido no modulo | `dd8d0bb` |
| EM-03 (media) | Logs podiam incluir destinatario, assunto, texto, HTML e conteudo de template. | Captura de `log` e logrus nao contem marcadores sinteticos nas rotas testadas; eventos operacionais permanecem, o fallback local envia e erros de SMTP continuam retornando ao chamador sem registrar detalhes. | Corrigido no modulo | `7d4a67e` |
| EM-04 (media) | JSON autorizado com `email` ou `email-template` nulo provocava panic em `Create`. | Campos ausentes ou nulos retornam 400 sem panic; criacao valida retorna 201 e persiste; chamadas sem permissao retornam 403 antes da validacao. | Corrigido no modulo | `f8f3504` |

Os testes `TestSecurityReproduction_*` passaram inicialmente **porque as falhas existiam**. Suas assercoes foram invertidas nas etapas correspondentes: atualmente passam somente quando o comportamento seguro testado esta presente. A auditoria original em [security-audit-2026-12-emails.md](security-audit-2026-12-emails.md) permanece como registro historico; detalhes da execucao estao em [security-remediation-plan-2026-12-emails.md](security-remediation-plan-2026-12-emails.md).

## Verificacao

- Antes das correcoes, `go test ./...` solicitou ajuste de `go.mod`; `go test -mod=mod ./...` passou e alterou apenas a diretiva `go` de 1.20 para 1.21. A mudanca foi registrada separadamente em `1c3420f`.
- `go test ./... -run 'TestSecurityReproduction_|TestSecurityTrustedSMTP' -count=1`: passou apos as correcoes e novamente nesta verificacao do relatorio.
- `go test ./... -count=1`: passou apos cada etapa, no encerramento e novamente nesta verificacao do relatorio. O pacote `migrations` nao possui testes.
- `go test -race ./... -count=1`: passou no encerramento; houve aviso de compilacao C em `go-sqlite3` sobre descarte de qualificador `const`, sem falha de teste.
- `git diff --check`: passou na revisao das etapas e antes da criacao deste relatorio.

Todos os testes SMTP utilizaram servidor local e certificados efemeros; os testes de logs utilizaram apenas marcadores sinteticos e nao imprimiram o conteudo capturado.

## Commits e estado

| Finalidade | Commit |
| --- | --- |
| Ajuste da versao minima do Go | `1c3420f` |
| Auditoria, plano e testes de reproducao, antes das correcoes | `268497c` |
| Correcoes isoladas EM-01, EM-02, EM-03, EM-04 | `6742c4e`, `dd8d0bb`, `7d4a67e`, `f8f3504` |
| Encerramento e registro operacional | `c7157da` |

Na verificacao anterior a criacao deste arquivo, `main` estava sete commits a frente de `origin/main`, sem push, e `.kilo/` estava nao rastreado. Este relatorio foi criado apos aqueles commits e nao foi adicionado ao staging nem commitado.

## Limites e acoes pendentes

- **Host/aplicacao:** verificar papeis ACL, autenticacao e consumidores de ponta a ponta; a autorizacao permitida foi exercitada em handlers locais, nao em um ambiente de producao. Decidir separadamente se o catalogo `/api/email-template-types`, mantido publico, deve ser restrito.
- **Operacao SMTP/worker:** conferir CA, cadeia, hostname e STARTTLS do servidor real e validar separadamente o worker da fila. Uma configuracao com certificado invalido deixara de enviar; nao desativar a verificacao para contornar o problema.
- **Operacao de dados e incidentes:** revisar acesso e retencao dos logs historicos, logs do host/broker/worker e avaliar, conforme incidente real, rotacao de credenciais ou revogacao de sessoes/tokens. Revisar TLS, proxy e Redis do ambiente quando aplicavel. Nenhuma dessas acoes externas foi executada.
- **Investigacao futura, nao confirmada como correcao:** `log.Fatal` no premailer, tentativa de `email.Send` apos falha de criacao em `SendEmailAsync`, modelo usado na contagem de emails e interpretacao de texto como HTML. Exigem reproducao segura e escopo proprio.

Conclusao: as quatro protecoes foram demonstradas no modulo testado. Testes verdes nao comprovam seguranca absoluta, configuracao correta do host ou estado da producao.
