package proxy

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"consultar-cpf/internal/types"
	"github.com/gorilla/websocket"
)

// JanelaRecusa é quanto tempo a injeção espera, depois de enviar o comando,
// por um fechamento da ElevenLabs recusando-o. Variável para os testes.
var JanelaRecusa = 1500 * time.Millisecond

// InjectContextualUpdate abre o monitor da conversa na ElevenLabs sem nenhum
// navegador conectado, envia um contextual_update e fecha.
//
// Se a ElevenLabs recusar (monitoramento desligado, chave sem permissão,
// conversa encerrada), ela fecha a conexão logo após o comando: esse
// fechamento vira o erro devolvido. Sem fechamento na janela, o envio conta
// como entregue.
func InjectContextualUpdate(ctx context.Context, wsBase, apiKey, conversationID, texto string) error {
	if strings.TrimSpace(texto) == "" {
		return errors.New("texto do contexto vazio")
	}
	cmd := types.ControlCommand{
		CommandType: types.CmdContextualUpdate,
		Parameters:  map[string]any{"contextual_update": texto},
	}

	hdr := http.Header{}
	hdr.Set("xi-api-key", apiKey)
	dialer := *websocket.DefaultDialer // respeita HTTP(S)_PROXY e NO_PROXY
	dialer.HandshakeTimeout = 10 * time.Second

	conn, resp, err := dialer.DialContext(ctx, buildUpstreamURL(wsBase, conversationID), hdr)
	if err != nil {
		if resp != nil {
			return fmt.Errorf("ElevenLabs recusou o monitor (HTTP %d): %s", resp.StatusCode, readRespBody(resp))
		}
		return fmt.Errorf("falha ao abrir o monitor da conversa: %w", err)
	}
	defer conn.Close()

	_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if err := conn.WriteJSON(cmd); err != nil {
		return fmt.Errorf("falha ao enviar o contexto: %w", err)
	}

	_ = conn.SetReadDeadline(time.Now().Add(JanelaRecusa))
	for {
		if _, _, err := conn.ReadMessage(); err != nil {
			var ce *websocket.CloseError
			if errors.As(err, &ce) {
				_, detail := formatCloseDetail(ce.Code, ce.Text)
				return errors.New(detail)
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				// Nenhuma recusa dentro da janela: entregue.
				_ = conn.WriteControl(websocket.CloseMessage,
					websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""),
					time.Now().Add(time.Second))
				return nil
			}
			return fmt.Errorf("conexão caiu logo após o envio: %w", err)
		}
		// Eventos normais da conversa: só continua esperando a janela.
	}
}
