package memory_test

import (
	"testing"

	"github.com/aifimmunology/go-interlocutor"
	"github.com/aifimmunology/go-interlocutor/store/memory"
	"github.com/aifimmunology/go-interlocutor/storetest"
)

func TestConformance(t *testing.T) {
	storetest.Run(t, func(t *testing.T) interlocutor.Store[storetest.Item] {
		return memory.New[storetest.Item]()
	})
}
