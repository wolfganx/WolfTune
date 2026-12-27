# WolfTune 🐺

[![Versão](https://img.shields.io/github/v/release/wolfganx/WolfTune?label=vers%C3%A3o&color=58a6ff)](../../releases)
[![Downloads](https://img.shields.io/github/downloads/wolfganx/WolfTune/total?label=downloads&color=3fb950)](../../releases)
[![Licença MIT](https://img.shields.io/github/license/wolfganx/WolfTune?label=licen%C3%A7a&color=8b949e)](LICENSE)
![Windows 10 e 11](https://img.shields.io/badge/Windows-10%20e%2011-0078d4)

**Limpeza, varredura e otimização de PC para Windows 10 e 11 — em linguagem simples, sem apagar nada sem você marcar e confirmar.**

🌐 [Site com dicas de PC](https://wolfganx.github.io) · 📸 [Instagram @wolftune.app](https://www.instagram.com/wolftune.app) · 💬 [Discord da alcateia](https://discord.gg/SSDvprtDnV)

O WolfTune é a suíte de otimização do **wolfganx_**. Ele abre em **janela própria** (usa o WebView2, o motor do Edge que já vem no Windows — sem aba no navegador; se o WebView2 faltar, ele avisa e abre no navegador como reserva), pede **administrador** (limpar cache do Windows, TRIM, ponto de restauração e enxergar todos os processos exigem essa permissão) e faz tudo via **PowerShell, com os comandos visíveis no relatório** — você vê exatamente o que ele executou.

Um único arquivo `.exe`, sem instalador. Sem conta, sem cadastro, sem enviar dado nenhum pra internet.

## ⬇️ Como baixar e usar

1. Vá na página de **[Releases](../../releases)** deste repositório e baixe o `WolfTune-v1.0.0.exe` da versão mais recente.
2. (Opcional, recomendado) Confira o arquivo com o checksum SHA-256 publicado nas notas da versão — assim você sabe que baixou o arquivo certo.
3. Clique duas vezes no `.exe` e aceite o pedido de administrador.
4. Se o Windows mostrar o aviso de arquivo desconhecido, clique em **Mais informações → Executar assim mesmo** (explicação logo abaixo).
5. Comece pela categoria que você quer — e na Limpeza, se quiser só olhar, use o botão **Simular (não apaga nada)** primeiro.

**Requisitos:** Windows 10 ou 11 (64 bits). Nada mais: não precisa instalar nada além de baixar o `.exe`.

## ⚠️ Por que o Windows mostra um aviso ao abrir?

Sem vergonha nenhuma: o WolfTune **ainda não tem certificado de assinatura digital pago**. Esse certificado custa algumas centenas de dólares por ano, e o projeto está começando. Sem ele, o SmartScreen do Windows mostra "arquivo desconhecido" — o mesmo aviso que aparece pra qualquer programa novo sem certificado, bom ou ruim.

É exatamente por isso que o código é aberto aqui no GitHub: em vez de um selo desenhado no programa (que qualquer vírus também pode desenhar), você pode **ler o código**, ver os **comandos no relatório** e conferir o **checksum** do arquivo baixado. Baixe sempre daqui, da página oficial — nunca de link mandado por comentário ou mensagem de estranho.

## 🧰 As categorias

A tela inicial mostra tudo em cards grandes, cada um dizendo o que faz e o que **não** faz:

- **🧹 Limpeza** — cache e arquivos temporários com categorias de risco (✅ seguro já vem marcado / ⚠️ conferir e 🪟 sistema vêm desmarcados pra você decidir), **simular sem apagar**, progresso por item com cancelar, antes/depois de espaço livre, arquivos duplicados (SHA-256), maiores pastas e programas, limpeza de componentes do Windows (WinSxS/DISM), TRIM do SSD, "quem está crescendo" no disco e agendamento mensal. Senhas e histórico dos navegadores ficam.
- **🛡️ Varredura** — procura entradas suspeitas no PC (conexões e portas com o programa dono de cada uma, processo rodando de pasta estranha, nome falso de sistema, inicialização automática, tarefas agendadas, serviços, contas) e aparelhos/conexões na rede local (quem está na sua rede, quem está conectado ao seu PC, acesso remoto ligado). A varredura é **somente leitura**. Pra tirar algo suspeito da raiz existe a **remoção guiada**: caixinha em cada item, **nada vem pré-marcado** (programa conhecido que você usa, tipo Discord, vem com aviso destacado de que normalmente não precisa tirar), tela de confirmação listando exatamente o que foi marcado, ponto de restauração antes, e arquivo suspeito vai pra **quarentena** com botão Restaurar — nunca é apagado direto. Conta desconhecida e aparelho estranho na rede só recebem orientação em linguagem simples, nunca remoção automática.
- **⚡ Otimização** — só itens seguros e **reversíveis**: programas que iniciam com o Windows (ligar/desligar sem desinstalar), efeitos visuais, telemetria, modo de energia, sugestões/dicas, widgets (só Windows 11), apps em segundo plano (só Windows 10). Cada item explica o que faz, o que muda na prática, o risco e o estado atual — e tem botão **Desfazer** que restaura o valor anterior exato. Ponto de restauração criado antes.
- **❤️ Saúde do PC** — espaço livre/total do disco, saúde do SSD (SMART, quando acessível), RAM, CPU, tempo ligado e maiores pastas. Somente leitura.
- **📋 Relatório** — histórico da sessão (limpezas com antes/depois, otimizações aplicadas/desfeitas, varreduras e remoções) **incluindo todos os comandos PowerShell executados**, salvável em arquivo `.txt`.
- **🔎 Segurança e transparência** — página dentro do programa explicando o que ele nunca faz, por que pede administrador e por que o Windows mostra o aviso.

## 🚫 O que o WolfTune nunca faz

- Apagar sem você marcar e confirmar
- Enviar dados pra internet (ele roda só no seu PC; a interface é local)
- "Limpar RAM" — isso deixa o PC mais lento, não mais rápido; o Windows já gerencia a memória sozinho
- Desativar antivírus ou serviço essencial do Windows
- Mudar um ajuste sem guardar o valor anterior pra desfazer
- Remover item suspeito sem você marcar a caixa e confirmar
- Apagar arquivo suspeito direto (vai pra quarentena, com restaurar)
- Apagar conta de usuário ou "remover" aparelho da rede automaticamente

E sendo honesto: o WolfTune não promete deixar seu PC "10x mais rápido". Ele libera espaço de verdade, mostra o que está pesando ou estranho e desliga o que você não usa — o ganho depende do estado de cada PC.

## 🛠️ Como compilar do código

Você precisa do [Go](https://go.dev/dl/) instalado. O manifesto de administrador e o ícone são embutidos com a ferramenta `rsrc`:

```sh
# uma vez: instala o rsrc (embute manifesto UAC + ícone no .exe)
go install github.com/akavel/rsrc@latest

# gera o recurso (manifesto + ícone)
rsrc -manifest wolftune.manifest -ico wolftune.ico -arch amd64 -o rsrc_windows_amd64.syso

# testes
go vet ./... && go test ./...

# compila o .exe Windows x64 (janela própria, sem CMD)
GOOS=windows GOARCH=amd64 go build -ldflags "-s -w -H windowsgui -X main.appMode=1" -o WolfTune.exe .
```

Ou rode `./build.sh`, que faz esses passos na ordem.

## 📄 Licença

[MIT](LICENSE) — pode usar, estudar, modificar e compartilhar, mantendo o aviso de copyright.

---

Feito pelo **wolfganx_** 🐺 — dicas de otimização e IA no Instagram e no site do projeto.
