# Auditoria de seguranca do modulo emails (2026-12)

## Escopo e metodo

Root Git: `emails`; modulo Go 1.20 no historico, atualizado localmente para 1.21 pela resolucao de dependencias do Go 1.26.8. Revisao estatica dos controllers, rotas, modelos, envio SMTP, fila, templates, migracao, testes e README. O modulo depende da autenticacao/ACL, banco, configuracao e middleware do host Bolo; a configuracao e o estado de producao nao foram auditados. Nenhum ataque remoto foi realizado. Suite inicial: `go test ./...` falhou solicitando atualizacao do `go.mod`; `go test -mod=mod ./...` passou e alterou apenas `go 1.20` para `go 1.21`; depois `go test ./...` passou (cache).

Entradas: GET/POST/PATCH/PUT/DELETE em `/api/email` e `/api/email-template`, GET `/api/email-template-types`, opcoes de `NewEmailWithTemplate`, `SendEmailAsync`, `Email.Send`, `QueueToSend` e `Requeue`, variaveis de ambiente SMTP, dados persistidos e mensagens da fila. Limites de confianca: requisicao HTTP -> ACL -> banco; templates e variaveis -> corpo de email/logs; processo -> SMTP/TLS; processo -> broker. `bolo.SetResource` registra GET de lista, contagem e detalhe, POST de criacao e POST/PATCH/PUT de atualizacao. O README menciona somente PUT; as rotas alternativas tambem fazem parte do escopo.

## Candidatos estaticos (a reproduzir)

| ID | Severidade | Evidencia e pre-condicoes | Impacto e recomendacao |
| --- | --- | --- | --- |
| EM-01 | Alta | `EmailController.Query` nao chama `Can("find_email")`; `EmailTemplateController.Query`, `Count` e `FindOne` nao chamam `Can` (linhas 59, 40, 129, 155). `SetResource` expoe as rotas sem ACL automatica. Requer que o host exponha o plugin sem middleware de ACL equivalente e que haja registros. | Leitura nao autorizada de destinatarios, assunto, corpos e templates. Exigir `find_email` na lista e `find_email-template` nas tres leituras de template, preservando autorizacao das outras operacoes. |
| EM-02 | Alta | `Email.Send` define `TLSConfig` segundo `GO_ENV` e imediatamente sobrescreve com `InsecureSkipVerify: true` (linhas 98-101). Requer entrega SMTP ativa e atacante na rede ou servidor impostor. | SMTP pode aceitar certificado nao confiavel e expor credenciais/conteudo. Exigir verificacao TLS em todos os ambientes; testar contra servidor local com certificado nao confiavel. O host deve prover CA/SMTP validos. |
| EM-03 | Media | `Email.Send` registra destinatario e assunto na falta de configuracao, e corpo `Text` no modo desabilitado; `QueueToSend` registra `Text` e `HTML` quando desabilitado; `Requeue` registra destinatario/assunto; `NewEmailWithTemplate` registra o conteudo do template (Email.go:56-68, 115-124, 151-159, 198-203). Requer acesso aos logs e entrada com conteudo privado. | Dados pessoais, links ou tokens podem permanecer nos logs. Remover campos de mensagem/enderecamento dos logs; manter somente metadados nao sensiveis. |
| EM-04 | Media | `Create` de ambos controllers usa `body.Record.ID = 0` sem verificar se `email`/`email-template` esta ausente (EmailController.go:117-118, EmailTemplateController.go:99-100). Requer acesso autorizado a criacao e JSON sintaticamente valido sem registro. | Panic no handler pode interromper a requisicao, ou o processo sem recuperacao. Validar objeto ausente e responder 400. |

## Hipoteses e riscos condicionados

- `EmailTemplateModel.Render` usa `log.Fatal` em erros do premailer: um CSS/HTML persistido que provoque erro pode encerrar o processo. Precisa de caso deterministico local antes de classificar como confirmacao ou correcao.
- `EmailCountReq` aplica `SetDatabaseQueryForModel` com `EmailTemplateModel` em vez de `EmailModel`; pode afetar filtros/contagem, mas nao foi demonstrada escalada de acesso. Nao classificado como vulnerabilidade confirmada.
- `Email.Send` envia `Text` como `text/html` quando nao ha HTML; risco de interpretacao por cliente de email depende do conteudo e cliente. Nao confirmado como exploravel neste modulo.
- ACL configurada, isolamento de logs, certificados do SMTP, entrega em fila e regras do host podem reduzir ou aumentar os impactos. Credenciais, dados reais e estado de producao nao foram consultados.

## Reproducao controlada (antes das correcoes)

`security_reproduction_test.go` contem testes que **passam quando a falha existe**; seu prefixo nao indica protecao. `go test ./... -run TestSecurityReproduction_ -count=1` passou. `go test ./... -count=1` passou. Apos assercoes adicionais sobre contagem e captura de logs, o filtro focal voltou a passar. Os testes usam exclusivamente marcadores sinteticos e nao imprimem conteudo capturado.

| ID | Teste e evidencia observavel | Limite |
| --- | --- | --- |
| EM-01 | `TestSecurityReproduction_UnauthorizedReads`: contexto sem `find_email`/`find_email-template` leu registro sintetico na lista de email, lista/detalhe de template e contagem positiva. | Invoca handlers diretamente; nao demonstra middleware especifico de um host externo nem verificacao da producao. |
| EM-02 | `TestSecurityReproduction_UntrustedSMTPAccepted`: SMTP local com certificado efemero autoassinado completou handshake STARTTLS em `GO_ENV=production`. | Nao transmite credenciais nem entrega mensagem; prova somente aceitacao do certificado nao confiavel no caminho de envio direto. O caminho de fila depende do worker externo. |
| EM-03 | `TestSecurityReproduction_SensitiveLogFields`: captura de logrus e log padrao encontrou assunto, texto e HTML sinteticos nas rotas de entrega desabilitada e conteudo de template no debug. | Nao inspeciona agregadores/retencao do host. |
| EM-04 | `TestSecurityReproduction_MissingRecordPanics`: POST autorizado com objeto `null` provocou panic em ambos handlers `Create`. | Recuperacao de panic por middleware e impacto no processo dependem do host. |

Os quatro candidatos EM-01 a EM-04 estao confirmados dinamicamente neste modulo, com as pre-condicoes descritas. As hipoteses adicionais permanecem sem confirmacao e nao integram as correcoes planejadas sem prova adicional.

## Recomendacoes e limites

Reproduzir isoladamente os candidatos com dados sinteticos e testes que passam enquanto a falha existe; inverter as assercoes na correcao. Confirmar rotas equivalentes e comportamento negado/permitido. Esta auditoria e historica: o status posterior das correcoes pertence ao plano, nao a uma reescrita destes achados. Revisao de dependencias externas e infraestrutura de producao fica fora da prova local.
