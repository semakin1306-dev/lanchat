// Package discovery ищет соседей в локальной сети UDP-широковещанием.
// Никаких IP руками: узлы каждые 3 секунды кричат «я тут», совпадающие
// по отпечатку кода сети попадают в список.
package discovery

import (
	"encoding/json"
	"log"
	"net"
	"strconv"
	"time"

	"lanchat/internal/config"
	"lanchat/internal/hub"
	"lanchat/internal/netapi"
)

const announceEvery = 3 * time.Second

type announce struct {
	V    int    `json:"v"`
	ID   string `json:"id"`
	Name string `json:"name"`
	Port int    `json:"port"` // порт peer-API отправителя
	Net  string `json:"net"`  // отпечаток кода сети
}

// Run слушает анонсы и рассылает свои, пока жив процесс.
// peerPort — реально занятый порт peer-API (может отличаться от желаемого).
func Run(cfg *config.Config, h *hub.Hub, peerPort int) {
	port := cfg.Get().DiscoveryPort
	go listen(cfg, h, port)
	go announceLoop(cfg, port, peerPort)
}

func listen(cfg *config.Config, h *hub.Hub, port int) {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{Port: port})
	if err != nil {
		log.Printf("поиск соседей: не удалось слушать UDP :%d (%v) — "+
			"узел останется в одиночестве", port, err)
		return
	}
	defer conn.Close()

	buf := make([]byte, 2048)
	self := cfg.Get().ID
	for {
		n, src, err := conn.ReadFromUDP(buf)
		if err != nil {
			return
		}
		var a announce
		if json.Unmarshal(buf[:n], &a) != nil || a.V != 1 {
			continue
		}
		if a.ID == "" || a.ID == self || a.Port == 0 {
			continue
		}
		if a.Net != netapi.Fingerprint(cfg.SecretValue()) {
			continue // сосед с другим кодом сети — не наш
		}
		addr := net.JoinHostPort(src.IP.String(), strconv.Itoa(a.Port))
		h.SeePeer(a.ID, a.Name, addr)
	}
}

func announceLoop(cfg *config.Config, port, peerPort int) {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{Port: 0})
	if err != nil {
		log.Printf("поиск соседей: не удалось открыть сокет для анонсов: %v", err)
		return
	}
	defer conn.Close()

	t := time.NewTicker(announceEvery)
	defer t.Stop()
	for {
		c := cfg.Get()
		payload, err := json.Marshal(announce{
			V: 1, ID: c.ID, Name: c.Name, Port: peerPort,
			Net: netapi.Fingerprint(c.Secret),
		})
		if err == nil {
			for _, dst := range broadcastAddrs() {
				conn.WriteToUDP(payload, &net.UDPAddr{IP: dst, Port: port})
			}
		}
		<-t.C
	}
}

// broadcastAddrs собирает широковещательные адреса всех живых интерфейсов.
// Один только 255.255.255.255 на Windows с несколькими адаптерами уходит
// не туда, поэтому адресуем каждую подсеть явно.
func broadcastAddrs() []net.IP {
	out := []net.IP{net.IPv4bcast}
	ifaces, err := net.Interfaces()
	if err != nil {
		return out
	}
	for _, ifi := range ifaces {
		if ifi.Flags&net.FlagUp == 0 || ifi.Flags&net.FlagBroadcast == 0 {
			continue
		}
		addrs, err := ifi.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipnet, ok := a.(*net.IPNet)
			if !ok || ipnet.IP.To4() == nil {
				continue
			}
			ip := ipnet.IP.To4()
			mask := ipnet.Mask
			if len(mask) != 4 {
				continue
			}
			bcast := make(net.IP, 4)
			for i := 0; i < 4; i++ {
				bcast[i] = ip[i] | ^mask[i]
			}
			out = append(out, bcast)
		}
	}
	return out
}
