# Registrar a sessão de cada aba

Este procedimento grava no Herdr o comando que reabre a sessão de cada aba. Vale para qualquer harness que o Herdr esteja mostrando na aba, com o comando de retomada desse harness. Depois de um reinício, o Herdr sabe o que executar. O Herdr precisa estar aberto e `herdr pane list` precisa responder antes do primeiro comando.

O comando olha o processo de cada aba. Ele grava a sessão só quando ela pertence a uma única aba. Se a retomada gravada já é a mesma, ele não escreve de novo. Uma execução sem novidade é o resultado esperado do agendamento.

Rode os comandos no clone do herdr-recall, na máquina em que o Herdr está aberto.

## 1. Instalar o comando

```sh
install -m 755 scripts/herdr-recall-stamp "$HOME/.local/bin/herdr-recall-stamp"
```

O comando fica em `~/.local/bin/herdr-recall-stamp`. Ele ainda não grava nada.

## 2. Instalar a função

A função tem o mesmo nome nos três shells e chama o comando do passo 1.

No Fish:

```sh
mkdir -p "$HOME/.config/fish/functions"
cp scripts/herdr-recall-stamp.fish "$HOME/.config/fish/functions/herdr-recall-stamp.fish"
```

O Fish carrega a função na próxima chamada. Não é preciso abrir outro terminal.

No Bash e no Zsh:

```sh
mkdir -p "$HOME/.config/herdr-recall"
cp scripts/herdr-recall-stamp.sh "$HOME/.config/herdr-recall/herdr-recall-stamp.sh"
```

Acrescente esta linha ao fim de `~/.bashrc` e de `~/.zshrc`, se ela ainda não estiver lá:

```sh
[ -f "$HOME/.config/herdr-recall/herdr-recall-stamp.sh" ] && . "$HOME/.config/herdr-recall/herdr-recall-stamp.sh"
```

Abra um terminal novo. `type herdr-recall-stamp` precisa mostrar que é uma função. No Bash isso vale para um terminal interativo, porque o `~/.bashrc` padrão retorna cedo quando o shell não é interativo. O agendamento do passo 5 chama o comando direto e não depende da função.

## 3. Ver o que seria gravado

```sh
herdr-recall-stamp preview
```

A saída precisa ter estas três linhas:

```text
Já registrados:
Prontos:
Sem correspondência única:
```

`preview` não grava. `Já registrados` são as abas cuja retomada já está no Herdr. `Prontos` são as abas que `apply` vai gravar; cada uma aparece com o id da aba, o agente e os oito primeiros caracteres da sessão. `Sem correspondência única` são abas sem uma sessão exclusiva. Se aparecer `Use preview ou apply.` ou `O Herdr não aceitou o comando.`, pare e confira se o Herdr está aberto.

## 4. Gravar

```sh
herdr-recall-stamp apply
```

A última linha precisa ser `Registros confirmados:` seguida de um número. Zero é o resultado certo quando `Prontos` era zero: nada mudou e as retomadas anteriores continuam lá. Se uma aba trocar de sessão entre a leitura e a gravação, a linha `Preservado:` aparece e essa aba fica de fora.

## 5. Repetir a cada 10 minutos no Linux

A primeira execução ocorre 2 minutos depois que a sessão do usuário sobe. As seguintes ocorrem 10 minutos depois do fim da anterior.

```sh
mkdir -p "$HOME/.config/systemd/user"
cp contrib/systemd/user/herdr-recall-stamp.service "$HOME/.config/systemd/user/"
cp contrib/systemd/user/herdr-recall-stamp.timer "$HOME/.config/systemd/user/"
systemctl --user daemon-reload
systemctl --user enable --now herdr-recall-stamp.timer
systemctl --user list-timers herdr-recall-stamp.timer
```

A lista precisa mostrar `herdr-recall-stamp.timer`. A coluna NEXT é a próxima execução. Se o comando disser que não encontrou a unidade ou que não conectou na sessão do usuário, pare.

Para a unidade continuar depois de um reboot, sem um login aberto:

```sh
loginctl enable-linger "$USER"
loginctl show-user "$USER" -p Linger
```

A resposta precisa ser `Linger=yes`.

O journal da última execução mostra as mesmas linhas do passo 4:

```sh
journalctl --user -u herdr-recall-stamp.service -n 20 --no-pager
```

## 6. Repetir a cada 10 minutos no macOS

```sh
mkdir -p "$HOME/Library/LaunchAgents"
sed "s|__HOME__|$HOME|g" contrib/launchd/dev.herdr-recall.stamp.plist > "$HOME/Library/LaunchAgents/dev.herdr-recall.stamp.plist"
launchctl bootstrap "gui/$(id -u)" "$HOME/Library/LaunchAgents/dev.herdr-recall.stamp.plist"
```

Se o bootstrap disser que o serviço já está carregado, descarregue e carregue de novo:

```sh
launchctl bootout "gui/$(id -u)" "$HOME/Library/LaunchAgents/dev.herdr-recall.stamp.plist"
launchctl bootstrap "gui/$(id -u)" "$HOME/Library/LaunchAgents/dev.herdr-recall.stamp.plist"
```

Confira:

```sh
launchctl print "gui/$(id -u)/dev.herdr-recall.stamp"
```

A saída precisa conter `dev.herdr-recall.stamp` e o intervalo de 600 segundos. O agente também roda uma vez ao ser carregado e, a partir daí, a cada 10 minutos. Se o bootstrap falhar com outra mensagem, pare e não rode o bootout.

## 7. Conferir se a notificação ainda pode disparar

```sh
herdr-recall doctor
```

A última linha precisa ser `doctor ok`. Uma linha `warn` com `unknown` significa que a aba está publicada como desconhecida mesmo com a tela já classificável, e a notificação de fim de turno não dispara. O comando não altera o Herdr. Se aparecer `doctor fail`, o Herdr não respondeu. Com o agente enrolado, a mesma contagem aparece no painel web da máquina.
