# Técnicos auxiliares – SGP

Go, só biblioteca padrão, sem banco, 1 container. Regras e instalação: `README.md`. Responder sempre em português.

## Decisões do usuário (2026-12-28)

- Só entram usuários do SGP liberados no painel. O primeiro a configurar é administrador.
- Aplica às OS não encerradas. As encerradas ficam como estão.
- OS que já tem auxiliar: somar os da regra.
- Responsável trocado depois de tratada: ignorar a OS e deixar como está no SGP.
- O mais leve possível.
- Período por data de agendamento, escolhido pelo administrador em um calendário nas Configurações.

## Código

| Arquivo | Função |
|---|---|
| `ciclo.go` | `planejar` decide sem rede; `executar` altera em lotes e confirma |
| `sgp.go` | Cliente da API do SGP |
| `dados.go` | Configuração, regras e OS tratadas em um JSON com gravação atômica |
| `web.go` | Login, sessão e API do painel |
| `painel/` | Tela, embutida no programa |
| `sistema_test.go` | Testes com SGP simulado |

## API do SGP

- `POST /api/ura/ordemservico/list/` (filtro `status`: 0 aberta, 1 encerrada, 2 em execução, 3 pendente).
  Preferir a `/api/os/list/`, que devolve senha PPPoE, IP e endereço do cliente.
- `POST /api/os/update/id/{id}/` com `tecnico_auxiliar_adicionar`. Um auxiliar por requisição, porque
  a documentação é ambígua sobre o formato da lista.
- `GET /api/auth/info/` com Basic Auth confere o login.
- Não há endpoint que liste usuários nem campo de usuário desabilitado; `/api/ura/tecnicos/` traz só
  técnicos, com `id`, `username` e `nome`. Por isso existem os pedidos de acesso (BUG-001).
- O período é filtrado aqui, não na API: não se sabe se `data_agendamento_fim` inclui o último dia.
- A documentação não diz se `responsavel` e `tecnicos_auxiliares` trazem nome ou usuário. O código aceita os dois.

## Pendente

Ainda não rodou com o SGP real, e a imagem Docker ainda não foi construída. Começar em simulação.

## Antes de concluir uma mudança

Rodar `gofmt -l .`, `go vet ./...` e `go test ./...`. Bug corrigido ganha registro em `docs/BUGS.md` e teste.
Não gravar dados reais nem credenciais. A pasta
`C:\Users\Wesllen` é um repositório Git: antes de um commit, conferir com `git rev-parse --show-toplevel`.
