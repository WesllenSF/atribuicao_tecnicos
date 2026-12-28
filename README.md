# Técnicos auxiliares – SGP

Consulta as Ordens de Serviço (OS) do SGP e, quando o responsável é um técnico escolhido no painel,
adiciona os técnicos auxiliares definidos para ele.

Um único programa em Go, sem banco e sem dependências externas, em um container. O painel se adapta
a computador e celular.

## Instalar

No SGP, crie um token em *Sistema → Ferramentas → Painel Admin → Tokens*. Ele precisa poder listar
técnicos, listar OS e alterar OS.

```sh
docker compose up -d --build
docker compose logs auxiliares     # mostra o código de instalação
```

Abra `http://<IP-do-servidor>:5556` e informe o código, a URL do SGP, o App, o token e o seu usuário e senha
do SGP. Você vira o administrador.

O sistema começa em **simulação**: mostra quais OS receberiam auxiliares, sem alterar nada. Crie as
regras, confira a lista e ligue *Configurações → Alterar as OS no SGP*.

### Abrir de outros computadores

O painel abre na porta 5556 em todas as redes do servidor. Se ele tiver IP público, limite ao IP
interno com um arquivo `.env` (o Docker costuma passar por cima do firewall do Linux, como o ufw):

```
PUBLICAR=<IP-interno-do-servidor>:5556
```

O login usa a senha do SGP. Fora de uma rede confiável, coloque o painel atrás de um proxy com HTTPS.

Se o SGP não tiver HTTPS, use `PERMITIR_HTTP=1`. A senha e o token passam abertos pela rede.

## Regras

- Vale para OS Aberta, Em execução e Pendente. Encerrada nunca é alterada.
- Em *Configurações → Período das OS*, o administrador escolhe no calendário o primeiro e o último dia de
  agendamento. Só as OS agendadas nesses dias são alteradas; OS sem agendamento ficam de fora. Sem último
  dia, vale dali em diante. Sem período, valem todas as OS não encerradas.
- Auxiliares colocados manualmente ficam; o sistema só acrescenta os que faltam.
- Cada OS é tratada **uma única vez**. Depois disso, trocar o responsável, retirar um auxiliar no SGP
  ou mudar a regra não faz o sistema mexer nela de novo.
- Depois de alterar, o sistema relê as OS para confirmar. Se falhar, tenta até 5 vezes e mostra no
  Histórico. SGP fora do ar não conta como tentativa.
- Dois técnicos com o mesmo nome no SGP: se a OS trouxer só o nome, ela não é alterada e o painel avisa.

## Acesso

A API do SGP não tem lista de usuários. Para liberar alguém, digite o usuário na aba *Acesso* ou peça para
a pessoa tentar entrar: com a senha correta, ela aparece em *Aguardando liberação*.

Só entram usuários do SGP liberados na aba *Acesso*. Usuário comum cuida das regras; administrador
também altera URL, token, tempo de consulta e acessos. A senha é conferida no SGP a cada login e nunca
é guardada. A sessão dura 8 horas: quem for desativado no SGP só perde o acesso ao fim dela, ou na
hora se for retirado na aba *Acesso*.

## Manutenção

Os dados ficam no volume `dados`, no arquivo `dados.json`. Ele contém o token do SGP sem criptografia:
trate o backup como senha.

Se ninguém conseguir mais entrar (por exemplo, o endereço do SGP mudou):

```sh
docker compose stop
docker compose run --rm auxiliares reconfigurar
docker compose up -d
docker compose logs auxiliares     # novo código; as regras são mantidas
```
