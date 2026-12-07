# Plano de remediacao de seguranca: emails (2026-12)

Base: [auditoria historica](security-audit-2026-12-emails.md), `security_reproduction_test.go`; suite e reproducoes passaram antes das correcoes (`go test ./... -count=1` e `go test ./... -run TestSecurityReproduction_ -count=1`). Esse verde significa **falhas existentes**, nao protecao. `go.mod` passou de Go 1.20 a 1.21 para resolver dependencias com Go 1.26.8; registrar a alteracao em commit de prerequisito separado, sem mistura com achados. Auditoria, este plano e testes de reproducao ficam em outro commit preparatorio (`auditoria e plano de seguranca`), antes da primeira correcao.

## Regra de execucao

Executar as etapas na ordem abaixo, uma por vez. Cada etapa deve inverter a reproducao correspondente para uma regressao que falharia sem protecao, testar comportamento observavel e caminhos alternativos, executar o filtro focal com matches reais e `go test ./... -count=1`, registrar comandos/resultados/ressalvas aqui, revisar status/diff/diff --check/log/staged e criar commit isolado so com arquivos desta etapa. Somente avancar apos confirmar hash, testes e estado Git. Nao atribuir seguranca do modulo a configuracao/estado de producao nao testados.

## Etapa 1: restringir leitura de emails e templates (EM-01, alta)

- Em `EmailController.Query`, exigir `find_email` antes do banco. Em `EmailTemplateController.Query`, `Count` e `FindOne`, exigir `find_email-template` antes do banco. Reusar resposta 403 dos controllers. `EmailController.Count` e `FindOne` ja exigem `find_email`.
- Cobrir GET `/api/email`, `/api/email/count`, `/api/email/:id`, `/api/email-template`, `/api/email-template/count`, `/api/email-template/:id`, inclusive caminhos de recurso registrados pelo host. Manter criacao e atualizacao POST/PATCH/PUT `/:id` e exclusao sob suas permissoes existentes.
- Inverter `TestSecurityReproduction_UnauthorizedReads` para negar as quatro leituras; verificar ausencia de registros/contagem no corpo. Adicionar testes de permissoes positivas e negativas para todas as seis leituras e roteamento HTTP local quando viavel. O teste deve falhar se uma das quatro checagens for removida.
- Focal: `go test ./... -run 'TestSecurityReproduction_UnauthorizedReads|TestSecurityAuthorizedReads' -count=1`; suite: `go test ./... -count=1`. Atualizar README (permissao `find_email-template`, GET de contagem e respostas 403); impacto: consumidores e papeis do host devem receber acesso explicito, nao permissao indiscriminada. Commit: `restringir leitura de emails e templates`.

## Etapa 2: validar certificados SMTP (EM-02, alta)

- Em `Email.Send`, eliminar ambas configuracoes com `InsecureSkipVerify`; usar verificacao padrao de cadeia/nome em qualquer `GO_ENV`. Preservar os retornos de erro. Caminhos: `Send`, fallback `QueueToSend` sem broker, `SendEmailAsync`; fila externa e worker requerem auditoria do responsavel pelo host.
- Inverter `TestSecurityReproduction_UntrustedSMTPAccepted` para exigir erro de envio e rejeicao da negociacao TLS com certificado nao confiavel em `GO_ENV=production` e desenvolvimento. Adicionar prova de handshake e envio com certificado confiavel e hostname correspondente em SMTP local isolado, para evitar falso positivo causado por quebra geral de entrega.
- Focal: `go test ./... -run 'TestSecurityReproduction_UntrustedSMTPAccepted|TestSecurityTrustedSMTP' -count=1`; suite: `go test ./... -count=1`. Documentar TLS/CA/hostname no README. Risco operacional: SMTP de producao com CA nao confiavel ou nome incorreto deixara de funcionar; responsavel pelo ambiente deve corrigir servidor e cadeia, nao reintroduzir bypass. Commit: `validar certificados smtp`.

## Etapa 3: remover dados sensiveis dos logs (EM-03, media)

- Em `Email.Send`, `QueueToSend`, `Requeue` e `NewEmailWithTemplate`, remover campos `to`, `subject`, `text`, `html`, conteudo de template e identificadores possivelmente controlados pelo cliente. Manter somente eventos operacionais fixos e, quando necessario, numero de tentativa. Inspecionar erros SMTP e logs de `emails.go` para nao registrar conteudo sensivel, sem esconder erro do chamador. Nao alterar payload de fila.
- Inverter `TestSecurityReproduction_SensitiveLogFields`: capturar `log` e logrus sem imprimir marcadores e exigir ausencia de todos marcadores sinteticos em configuracao ausente, entrega desabilitada, reenvio, limite e template debug; exigir que os eventos operacionais ainda existam. Cobrir modo fila habilitada se puder ser isolado com broker falso; nao executar captura de log global em paralelo.
- Focal: `go test ./... -run TestSecurityReproduction_SensitiveLogFields -count=1`; suite: `go test ./... -count=1`. README: logs nao incluem dados de mensagem. Responsavel pelo host: revisar acesso/retencao e eventual tratamento de logs historicos; logs de broker/worker/ORM fora da prova. Commit: `remover dados sensiveis dos logs`.

## Etapa 4: validar registro na criacao (EM-04, media)

- Em `EmailController.Create` e `EmailTemplateController.Create`, verificar `body.Record == nil` apos Bind e antes de `record.ID`, devolver 400. Preservar autorizacao `create_email`/`create_email-template` antes do bind, chaves JSON e criacao valida com 201.
- Inverter `TestSecurityReproduction_MissingRecordPanics`: para POST autorizado com campo `null`, ausente ou JSON `null` exigir 400 sem panic. Testar 403 para nao autorizado, 201 e registro persistido para corpo valido, ambos os recursos, inclusive roteador local quando possivel. POST/PATCH/PUT `/:id` usam Update: revisar seus tratamentos de `null` sem confundir com panic confirmado em Create.
- Focal: `go test ./... -run 'TestSecurityReproduction_MissingRecordPanics|TestSecurityCreate' -count=1`; suite: `go test ./... -count=1`. Documentar chaves obrigatorias e 400 no README. Commit: `validar registro na criacao`.

## Status e operacao

| Achado | Status | Testes/commit | Limites e risco residual |
| --- | --- | --- | --- |
| EM-01 | Corrigido no modulo | `go test ./... -run 'TestSecurityReproduction_UnauthorizedReads|TestSecurityAuthorizedReads' -count=1` e `go test ./... -count=1`: passaram; commit `6742c4e`. | Handlers diretos cobertos; middleware, roteamento e papeis reais do host nao verificados. |
| EM-02 | Corrigido no modulo | `go test ./... -run 'TestSecurityReproduction_UntrustedSMTPAccepted|TestSecurityTrustedSMTP' -count=1` e `go test ./... -count=1`: passaram; commit `dd8d0bb`. | CA/hostname reais e worker externos nao verificados; fixture STARTTLS local rejeita CA desconhecida e nome divergente e entrega com CA confiavel. |
| EM-03 | Corrigido no modulo | `go test ./... -run TestSecurityReproduction_SensitiveLogFields -count=1` e `go test ./... -count=1`: passaram; commit `7d4a67e`. | Logrus e log padrao deste modulo cobertos; logs historicos e de host/broker/worker nao verificados. |
| EM-04 | Corrigido no modulo | `go test ./... -run 'TestSecurityReproduction_MissingRecordPanics|TestSecurityCreate' -count=1` e `go test ./... -count=1`: passaram; hash registrado no encerramento. | Router local sem permissao retorna 403; 400/201 observados nos handlers com papel administrador; recovery do host nao verificado. Updates POST/PATCH/PUT com body `null` preservam registro e retornam 200, sem panic confirmado. |

`/api/email-template-types` e catalogo de metadados, nao vazamento confirmado de registros: preservar contrato publico atual. Se o host desejar catalogo privado, definir politica e permissao fora desta remediacao. `log.Fatal` no premailer, contagem `EmailCountReq` e tipo de corpo de texto sao hipoteses separadas, sem reproducao de seguranca; nao registra-las como corrigidas. Acoes fora deste modulo: revisao de papeis ACL e consumidores (host), certificado/CA/STARTTLS SMTP e worker (operacao), revisao de logs coletados e acessos (operacao), eventuais credenciais expostas e rotacao sob avaliacao do host. Nenhuma dessas acoes foi executada.
