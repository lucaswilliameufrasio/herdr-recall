# VPS Linux com Docker Compose

Este procedimento prepara **uma instância** do servidor. O agente continua em
cada máquina com Herdr; não é executado no container. A VPS executa uma imagem
construída e testada fora dela. Não há blue-green: a troca do container causa
indisponibilidade breve, e rollback de imagem não desfaz migração do SQLite.

**Ainda não validado em uma VPS.** Em 2026-11-29 o script `deploy/rehearse.sh`
passou num ensaio local, Docker rootless, arquitetura amd64: imagem, `/healthz`,
proxy HTTPS que bloqueia `/acesso/setup`, setup só com token, cookie `Secure`,
`HttpOnly` e `SameSite=Strict` no login HTTPS, segunda instância recusada no
mesmo banco, restauração do diretório parado numa instância nova, cópia
truncada que não sobe, e rollback desse diretório. A cópia ficou no mesmo disco
e não prova sobrevivência a perda do host. Em rootless, o uid `65532` de dentro
do container não é o uid `65532` do host; quem copia precisa enxergar esse
usuário no namespace. Não exponha o painel numa VPS só com esse ensaio.

## Condições de segurança

- Linux com Docker Engine e Compose v2. O processo escuta em `0.0.0.0:8788`
  **dentro** do container (`RECALL_BIND` e `RECALL_ALLOW_CLEARTEXT=1`). Isso
  não publica a porta na internet: o Compose publica só `127.0.0.1` no host.
  Um proxy no host usa `http://127.0.0.1:8788`. Um proxy em outro container,
  na mesma rede, usa `http://recall:8788`. Não use `network_mode: host`.
  Não publique `8788` em `0.0.0.0` nem no firewall. O HTTP sem TLS existe só
  nesse trecho privado; o proxy termina o TLS. Em Docker rootless, `127.0.0.1`
  publicado pode ser o loopback do daemon, não o do host: se o proxy no host
  não alcançar a porta, coloque-o na mesma rede e use `http://recall:8788`.
- Fora de loopback o setup exige um token. No container ele é o arquivo
  `/data/setup-token`, modo 0600, dono `65532`, apontado por
  `RECALL_SETUP_TOKEN_FILE`. O valor não entra na variável de ambiente, para
  não aparecer em `docker inspect`. Um processo local ainda pode usar
  `RECALL_SETUP_TOKEN`. Os dois juntos recusam subir. Sem o arquivo, ou depois
  de apagá-lo, o setup fora de loopback responde 403. O formulário pede o
  token; a API também aceita `X-Setup-Token`. Bloquear `/acesso/setup` no
  proxy público continua útil. Faça o primeiro acesso por túnel SSH ou pela
  rede privada.
- O servidor não confia em `X-Forwarded-Proto` nem em outro cabeçalho de proxy.
  Com `RECALL_COOKIE_SECURE=1` (padrão deste Compose) ele mesmo marca
  `recall_session` como `Secure`, `HttpOnly` e `SameSite=Strict`. Não exponha
  HTTP público. Confira esses três atributos no `Set-Cookie` do login HTTPS.
- O banco contém caminhos e identificadores privados. Proteja host, diretório,
  backups, acesso SSH, proxy e certificado. Um healthcheck não verifica backup.

## 1. Preparar imagem fora da VPS

Use um pacote de release Linux da arquitetura da VPS e confira `SHA256SUMS`
conforme o [README](../README.md#instalação). Em uma máquina de build com Docker,
extraia o pacote num diretório novo e confirme o caminho do executável
`herdr-recall-server`. Copie o executável e `deploy/Dockerfile` para um
diretório de build vazio. A versão do binário deve ser a desejada:

```sh
./herdr-recall-server --version
docker build -t REGISTRY/PROJETO:VERSAO .
```

`sh deploy/build-image.sh` monta, na máquina de build, as imagens locais
`herdr-recall:linux-amd64` e `herdr-recall:linux-arm64`. O binário de cada
arquitetura é compilado antes e só copiado para a imagem `scratch`; o script
não executa o binário da outra plataforma e não publica registry. O workflow
`.github/workflows/image.yml` dispara só com `workflow_dispatch` e também não
publica. Conferir `docker image inspect` não substitui um push nem um deploy.

Substitua o nome da imagem e publique-a no seu registry com o procedimento
dele. Registre o **digest** retornado pelo registry e confira a arquitetura da
imagem; ao montar em máquina de arquitetura diferente, ajuste a plataforma do
build para corresponder ao binário. Não use `latest` na VPS. A imagem não
contém shell nem utilitários.

## 2. Preparar a VPS

Escolha um diretório absoluto de dados persistente, fora de releases e do
checkout. No host, crie-o vazio com acesso somente ao UID/GID `65532:65532`
do container; em Docker rootless, mapeamento de UID pode exigir configuração
específica. Confira escrita pelo container antes de servir tráfego. Não altere
permissões de um diretório que já contenha dados sem verificar seu proprietário.
Não use armazenamento efêmero.

Transfira `deploy/compose.yaml`. Se o proxy estiver na mesma rede Docker e a
porta não deve aparecer no host, transfira também `deploy/compose.rede.yaml`
(Compose v2.24 ou mais novo) e passe os dois arquivos no `-f`. Configure o
ambiente do operador. Os exemplos abaixo são para um shell POSIX (`sh`), não Fish:

```sh
export RECALL_IMAGE='REGISTRY/PROJETO@sha256:DIGEST_COMPLETO'
export RECALL_DATA_DIR='/CAMINHO/ABSOLUTO/DADOS'
docker compose -f compose.yaml config
```

Grave o token só no arquivo `$RECALL_DATA_DIR/setup-token`, modo 0600, dono
do mesmo uid que escreve em `/data`. Não o exporte. Substitua a imagem e o
diretório pelos reais. O token não entra na imagem nem neste repositório.
Confirme a imagem por digest e o caminho antes de continuar.
Instale e configure separadamente um proxy HTTPS existente, com a proteção
descrita acima. O upstream é `http://127.0.0.1:8788` para um proxy no host, ou
`http://recall:8788` para um proxy na mesma rede. Não sobrescreva a
configuração compartilhada de outros serviços. Valide a configuração do proxy
antes de recarregá-la.

## 3. Subir e inicializar

Confirme que a porta 8788 está livre e que o bloqueio do setup no proxy já foi
aplicado. Então:

```sh
docker compose -f compose.yaml pull
docker compose -f compose.yaml up -d
curl -fsS http://127.0.0.1:8788/healthz
```

A última linha deve responder `ok`. Se falhar, pare e examine
`docker compose -f compose.yaml logs --tail=100`; não prossiga com o setup.
Nunca inclua tokens, senhas ou dados de sessão em logs compartilhados.

No computador do operador, abra um túnel SSH para a VPS:

```sh
ssh -N -L 8788:127.0.0.1:8788 USUARIO@VPS
```

Com o túnel aberto, acesse `http://127.0.0.1:8788/acesso/setup` no navegador
local. No campo do token, digite o conteúdo de `setup-token`; em seguida
crie a senha e entre. Feche o túnel ao terminar. Confirme que
`https://SEU-DOMINIO/acesso/setup` é negado pelo proxy, ou que sem o token a
rota não cria operador, e que a resposta de login HTTPS inclui `Secure`,
`HttpOnly` e `SameSite` no cookie. Teste o painel HTTPS e o enrolamento de um
agente pela URL HTTPS; só então considere liberar o uso. O token pode sair do
ambiente depois que o operador existir: sem ele, e fora de loopback, o setup
responde 403.

## Atualização e rollback

Antes de atualizar, faça e teste um backup consistente como abaixo. Registre o
digest atual; obtenha e valide o novo digest fora da VPS. Defina `RECALL_IMAGE`
com o novo digest, execute novamente os comandos do passo 3 e verifique o
healthcheck **e** o acesso HTTPS. Uma falha pode deixar o serviço indisponível;
não existe troca automática nem bloqueio entre deploys simultâneos. Não rode
dois deploys ao mesmo tempo.

Para tentar rollback, pare a alteração de tráfego e consulte a compatibilidade
da versão anterior com o esquema atual. Se compatível, defina o digest anterior
e execute `docker compose -f compose.yaml up -d`; confira saúde e HTTPS. Se
incompatível, restaurar o backup anterior também reverte dados recebidos desde
o backup: avalie essa perda antes de qualquer restauração. Não execute duas
versões simultaneamente sobre o mesmo banco.

## Backup e restauração

O SQLite pode usar arquivos auxiliares; copiar só `server.db` com o servidor
ativo, por fora do processo, não é um backup consistente. Com o processo no ar,
o operador autenticado usa **Gravar cópia** no painel (ou `POST /copias` com o
CSRF da sessão). O servidor executa `VACUUM INTO` e grava
`backups/recall-<instante>.db` ao lado do banco, em modo `0600`. A resposta
traz só o nome do arquivo e não aceita um caminho escolhido pelo cliente. Com
o processo parado, `herdr-recall-server --backup --db CAMINHO` faz a mesma
cópia e sai. Se o servidor ainda estiver de pé, esse comando recusa com
`outra instância`. Copiar o diretório inteiro com o serviço parado continua
válido: `docker compose -f compose.yaml stop recall`, confirme que parou, copie
o diretório e reinicie com `docker compose -f compose.yaml start recall`. A
cópia no mesmo disco não sobrevive à perda desse disco. Leve o arquivo para
outro lugar e teste a restauração num diretório e numa instância isolados, sem
apontar agentes para ela. Não substitua o banco de produção sem avaliar perda
de dados, parar o serviço e preservar uma cópia do estado atual.

## Outra plataforma

O contrato portátil é imagem imutável, diretório persistente, uma instância,
HTTP só na rede privada e verificação em `/healthz`. Não há manifesto pronto
para um orquestrador específico. O que a plataforma precisa fazer:

- Rodar a imagem com `RECALL_BIND=0.0.0.0:8788`, `RECALL_ALLOW_CLEARTEXT=1`,
  `RECALL_COOKIE_SECURE=1` e o token em `/data/setup-token` (modo 0600).
- Encaminhar o proxy para a porta 8788 do container, não para o loopback do
  host. Se a plataforma recusar uma porta fixa publicada no host, use
  `deploy/compose.rede.yaml` ou apague a chave `ports`.
- Guardar `/data` num volume persistente, dono `65532:65532`.
- Terminar TLS no proxy, ou no processo com `--tls-cert` e `--tls-key`.
  No segundo caso não use `--allow-cleartext`. A chave fica em arquivo
  comum, modo `0600`, e não entra na linha de comando como conteúdo. A
  receita deste arquivo continua com o TLS no proxy e HTTP só no trecho
  privado. O processo não lê cabeçalho de proxy.

Não há troca sem queda: o banco é um SQLite e duas versões não podem abri-lo
ao mesmo tempo. Use a estratégia que recria o container.
