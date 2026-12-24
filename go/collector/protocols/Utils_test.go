package protocols

import (
	"testing"

	"github.com/saichler/l8pollaris/go/types/l8tpollaris"
)

// A value that cannot be encoded fails the job, and no partial result is left to send.
func TestSetResultFailedEncode(t *testing.T) {
	job := &l8tpollaris.CJob{ErrorCount: 2, Result: []byte("old")}
	err := SetResult(job, &l8tpollaris.CMap{Data: map[string][]byte{"\xff": []byte("x")}})
	if err == nil {
		t.Fatal("expected an error")
	}
	if job.Result != nil || job.Error == "" || job.ErrorCount != 3 {
		t.Fatalf("result=% x error=%q count=%d", job.Result, job.Error, job.ErrorCount)
	}
}

func TestSetResult(t *testing.T) {
	job := &l8tpollaris.CJob{ErrorCount: 2}
	err := SetResult(job, &l8tpollaris.CMap{Data: map[string][]byte{"a": []byte("x")}})
	if err != nil || job.Error != "" || job.ErrorCount != 0 || len(job.Result) <= 4 {
		t.Fatalf("err=%v result=% x error=%q count=%d", err, job.Result, job.Error, job.ErrorCount)
	}
}
