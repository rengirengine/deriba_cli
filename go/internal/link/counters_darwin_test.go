package link

import (
	"encoding/binary"
	"testing"
)

// statisticsMessage returns an RTM_IFINFO2 message with these counters. In a real list, the message has 160
// bytes and is followed by the address of the interface.
func statisticsMessage(interfaceIndex uint16, counters Counters) []byte {
	message := make([]byte, 180)
	binary.LittleEndian.PutUint16(message, uint16(len(message)))
	message[messageTypeOffset] = interfaceStatisticsMessage
	binary.LittleEndian.PutUint16(message[interfaceIndexOffset:], interfaceIndex)
	binary.LittleEndian.PutUint64(message[receivedPacketsOffset:], counters.ReceivedPackets)
	binary.LittleEndian.PutUint64(message[sentPacketsOffset:], counters.SentPackets)
	binary.LittleEndian.PutUint64(message[receivedBytesOffset:], counters.ReceivedBytes)
	binary.LittleEndian.PutUint64(message[sentBytesOffset:], counters.SentBytes)
	return message
}

func TestParseInterfaceCounters(t *testing.T) {
	want := Counters{
		ReceivedBytes:   1132594176,
		SentBytes:       1007696896,
		ReceivedPackets: 55426404,
		SentPackets:     27100147,
	}
	// The address messages of an interface follow its statistics message.
	addressMessage := make([]byte, 76)
	binary.LittleEndian.PutUint16(addressMessage, uint16(len(addressMessage)))
	addressMessage[messageTypeOffset] = 0xc
	interfaceList := append(statisticsMessage(3, Counters{ReceivedBytes: 1}), addressMessage...)
	interfaceList = append(interfaceList, statisticsMessage(14, want)...)
	counters, found := parseInterfaceCounters(interfaceList, 14)
	if !found || counters != want {
		t.Fatalf("counters of interface 14: %+v, %v", counters, found)
	}
	if _, found = parseInterfaceCounters(interfaceList, 15); found {
		t.Fatal("the list does not contain interface 15")
	}
	// A truncated list does not contain the counters.
	if _, found = parseInterfaceCounters(interfaceList[:len(interfaceList)-100], 14); found {
		t.Fatal("a message that is cut off must not be read")
	}
	if _, found = parseInterfaceCounters([]byte{0, 0, 5, 0x12}, 14); found {
		t.Fatal("a message without a length must end the list")
	}
}

func TestReadCountersOfTheLoopbackInterface(t *testing.T) {
	_, err := ReadCounters("lo0")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = ReadCounters("deriba-none0"); err == nil {
		t.Fatal("an interface that does not exist must be an error")
	}
}
