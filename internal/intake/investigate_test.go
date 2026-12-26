package intake

import "testing"

func TestCutAnswerKeepsTheReadablePart(t *testing.T) {
	got := cutAnswer("{\"answer\":\"Причина: урок уже отмечен.\\nДальше: \\\"проверьте\\\" список\\")
	want := "Причина: урок уже отмечен.\nДальше: \"проверьте\" список…\n\n(Ответ обрезан по длине.)"
	if got != want {
		t.Fatalf("%q", got)
	}
	if cutAnswer("no json here") != "" {
		t.Fatal("nothing to keep")
	}
}
