package channel

import "github.com/rs/zerolog/log"

const maxInboundMessageBuffer = 1000

func appendInboundMessages(platform string, buffer []InboundMessage, messages ...InboundMessage) []InboundMessage {
	if len(messages) == 0 {
		return buffer
	}
	buffer = append(buffer, messages...)
	if overflow := len(buffer) - maxInboundMessageBuffer; overflow > 0 {
		log.Warn().
			Str("platform", platform).
			Int("dropped", overflow).
			Int("capacity", maxInboundMessageBuffer).
			Msg("inbound message buffer full; dropping oldest messages")
		copy(buffer, buffer[overflow:])
		for i := len(buffer) - overflow; i < len(buffer); i++ {
			buffer[i] = InboundMessage{}
		}
		buffer = buffer[:len(buffer)-overflow]
	}
	return buffer
}

func popInboundMessage(buffer []InboundMessage) (InboundMessage, []InboundMessage, bool) {
	if len(buffer) == 0 {
		return InboundMessage{}, buffer, false
	}
	msg := buffer[0]
	if len(buffer) == 1 {
		buffer[0] = InboundMessage{}
		return msg, buffer[:0], true
	}
	copy(buffer, buffer[1:])
	buffer[len(buffer)-1] = InboundMessage{}
	return msg, buffer[:len(buffer)-1], true
}
