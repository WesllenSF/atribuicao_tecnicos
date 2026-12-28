# Bugs

## BUG-001 – Lista incompleta e com desabilitados na aba Acesso

- **Onde:** aba Acesso, sugestões do campo Usuário (visto pelo usuário em 2026-12-28).
- **Sintoma:** faltavam usuários do SGP e apareciam usuários desabilitados.
- **Causa:** as sugestões vinham de `/api/ura/tecnicos/`, que só traz técnicos e não informa quem está
  desabilitado. A API do SGP não tem lista de usuários.
- **Correção:** a lista foi retirada. Quem entra com usuário e senha aceitos pelo SGP, mas não está
  liberado, aparece em *Aguardando liberação*.
- **Teste:** `TestBug001PedidoDeAcesso`.
