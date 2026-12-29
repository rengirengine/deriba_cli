//go:build unix

package icmp

import (
	"bytes"
	"encoding/binary"
	"syscall"
	"testing"
	"time"
)

func timestampControlMessage(t *testing.T, receivedAt time.Time) []byte {
	t.Helper()
	timeval := syscall.NsecToTimeval(receivedAt.UnixNano())
	timevalBytes := binary.Size(timeval)
	control := make([]byte, syscall.CmsgSpace(timevalBytes))
	var header bytes.Buffer
	cmsghdr := syscall.Cmsghdr{Level: syscall.SOL_SOCKET, Type: syscall.SCM_TIMESTAMP}
	cmsghdr.SetLen(syscall.CmsgLen(timevalBytes))
	if err := binary.Write(&header, binary.NativeEndian, cmsghdr); err != nil {
		t.Fatalf("encoding the header of the control message: %v", err)
	}
	copy(control, header.Bytes())
	var data bytes.Buffer
	if err := binary.Write(&data, binary.NativeEndian, timeval); err != nil {
		t.Fatalf("encoding the time of the control message: %v", err)
	}
	copy(control[syscall.CmsgLen(0):], data.Bytes())
	return control
}

func TestKernelReceiveTimeSkipsOtherControlMessages(t *testing.T) {
	arrivedAt := time.Unix(1_800_000_000, 123_456_000)
	other := timestampControlMessage(t, arrivedAt)
	// Level 0 is not SOL_SOCKET on any supported system.
	binary.NativeEndian.PutUint32(other[syscall.CmsgLen(0)-8:], 0)
	control := append(other, timestampControlMessage(t, arrivedAt)...)
	got, found := kernelReceiveTime(control)
	if !found || !got.Equal(arrivedAt) {
		t.Fatalf("kernelReceiveTime = %v, %v; want %v", got, found, arrivedAt)
	}
	for name, control := range map[string][]byte{
		"without control messages":   nil,
		"a message of another level": other,
		"a truncated message":        timestampControlMessage(t, arrivedAt)[:6],
	} {
		if _, found := kernelReceiveTime(control); found {
			t.Errorf("%s: kernelReceiveTime returned a time", name)
		}
	}
}

func TestLoopbackRepliesCarryTheKernelReceiveTime(t *testing.T) {
	socket := listenOrSkip(t, ListenOptions{IPVersion: 4})
	defer socket.Close()
	if !socket.hasReceiveTimestamps {
		t.Skip("the system does not attach receive times to the packets of this socket")
	}
	for sequenceNumber := range uint16(5) {
		reply := requireLoopbackPing(t, socket, sequenceNumber)
		readAt := time.Now()
		// The control buffer still contains the control messages of the reply, which consist of the timestamp
		// message.
		control := socket.controlBuffer[:syscall.CmsgSpace(binary.Size(syscall.Timeval{}))]
		kernelTime, hasKernelTime := kernelReceiveTime(control)
		if !hasKernelTime || !reply.ReceivedAt.Equal(kernelTime) {
			t.Fatalf("reply %d: received at %v, want the time of the kernel %v (attached: %v)",
				sequenceNumber, reply.ReceivedAt, kernelTime, hasKernelTime)
		}
		if reply.ReceivedAt.After(readAt) {
			t.Fatalf("reply %d: received %v after the read", sequenceNumber, reply.ReceivedAt.Sub(readAt))
		}
	}
}

// Without a kernel timestamp, the reply has the time at which the process read it.
func TestALoopbackReplyWithoutTheKernelReceiveTime(t *testing.T) {
	socket := listenOrSkip(t, ListenOptions{IPVersion: 4})
	defer socket.Close()
	err := setIntegerSocketOption(socket.connection, syscall.SOL_SOCKET, syscall.SO_TIMESTAMP, 0)
	if err != nil {
		t.Fatal(err)
	}
	requireLoopbackPing(t, socket, 6)
}
