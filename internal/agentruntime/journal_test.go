package agentruntime

import (
	"bytes"
	"testing"

	p "build-studio/pkg/agentprotocol"
)

func TestTaskOutputRedactsAcrossWrites(t *testing.T) {
	ref := p.TaskRef{TaskID: p.ID(), Attempt: 1}
	task, err := createTaskJournal(t.TempDir(), storedTask{TaskRef: ref})
	if err != nil {
		t.Fatal(err)
	}
	r := &Runtime{secrets: []string{"secret-value"}}
	output := taskOutput{r: r, task: task, stream: "stdout"}
	for _, part := range [][]byte{[]byte("early\n"), []byte("secret-"), []byte("value "), {0xe4, 0xbd}, {0xa0}} {
		if _, err := output.Write(part); err != nil {
			t.Fatal(err)
		}
	}
	if err := output.flush(true); err != nil {
		t.Fatal(err)
	}
	var buffer bytes.Buffer
	for seq := uint64(1); seq <= task.seq; seq++ {
		event, err := task.read(seq)
		if err != nil {
			t.Fatal(err)
		}
		buffer.WriteString(event.Event.Data)
	}
	if buffer.String() != "early\n*** 你" {
		t.Fatalf("journal contents: %q", buffer.String())
	}
}
