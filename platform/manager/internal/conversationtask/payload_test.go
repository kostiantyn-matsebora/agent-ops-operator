package conversationtask

import "testing"

func TestEncodeDecodeRoundTrips(t *testing.T) {
	in := Payload{
		Verb: VerbClose, Conversation: "conv-1", CloseKind: CloseAuto,
		Reason: "because", IdleForMS: 1234, CascadeMember: true,
		Caller: "caller-1", Actor: "operator-1",
	}
	out, err := Decode(in.Encode())
	if err != nil {
		t.Fatal(err)
	}
	if out.Verb != in.Verb || out.Conversation != in.Conversation || out.CloseKind != in.CloseKind ||
		out.Reason != in.Reason || out.IdleForMS != in.IdleForMS || out.CascadeMember != in.CascadeMember ||
		out.Caller != in.Caller || out.Actor != in.Actor {
		t.Fatalf("round trip lost a field: got %+v, want %+v", out, in)
	}
}

func TestDecodeRejectsUndecodableBytes(t *testing.T) {
	if _, err := Decode([]byte("not json")); err == nil {
		t.Fatal("want an error for undecodable bytes")
	}
}

func TestQueueIsTheLiteralConvQueueName(t *testing.T) {
	if Queue != "conv" {
		t.Fatalf(`Queue = %q, want "conv"`, Queue)
	}
}
