//nolint:testpackage // Exercise the real HTTP routes with the production store.
package controller

import (
	"net/http/httptest"
	"testing"

	storepkg "github.com/cirruslabs/orchard/internal/controller/store"
	"github.com/cirruslabs/orchard/internal/controller/store/badger"
	"github.com/cirruslabs/orchard/pkg/client"
	v1 "github.com/cirruslabs/orchard/pkg/resource/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

func TestDeleteVMWithMoreEventsThanOneTransaction(t *testing.T) {
	logger := zap.NewNop().Sugar()

	store, err := badger.NewBadgerStore(t.TempDir(), true, logger)
	require.NoError(t, err)

	vm := v1.VM{Name: "verbose-vm", UID: "verbose-vm-uid"}
	bystander := v1.VM{Name: "quiet-vm", UID: "quiet-vm-uid"}
	require.NoError(t, store.Update(func(txn storepkg.Transaction) error {
		if err := txn.SetVM(bystander); err != nil {
			return err
		}

		if err := txn.AppendEvents([]v1.Event{
			{Kind: v1.EventKindLogLine, Timestamp: 1, Payload: "kept"},
		}, "vms", bystander.UID); err != nil {
			return err
		}

		return txn.SetVM(vm)
	}))

	// More log lines than Badger can delete in one transaction
	// (about 100 000 entries with the default options)
	events := make([]v1.Event, 10_000)
	for i := range events {
		events[i] = v1.Event{Kind: v1.EventKindLogLine, Timestamp: 1, Payload: "line"}
	}
	for range 12 {
		require.NoError(t, store.Update(func(txn storepkg.Transaction) error {
			return txn.AppendEvents(events, "vms", vm.UID)
		}))
	}

	controller := &Controller{store: store, logger: logger, insecureAuthDisabled: true}
	server := httptest.NewServer(controller.initAPI())
	t.Cleanup(server.Close)

	apiClient, err := client.New(
		client.WithAddress(server.URL),
		client.WithHTTPClient(server.Client()),
	)
	require.NoError(t, err)

	assert.NoError(t, apiClient.VMs().Delete(t.Context(), vm.Name))

	require.NoError(t, store.View(func(txn storepkg.Transaction) error {
		_, err := txn.GetVM(vm.Name)
		assert.ErrorIs(t, err, storepkg.ErrNotFound)

		page, err := txn.ListEventsPage(storepkg.ListOptions{Limit: 1}, "vms", vm.UID)
		if err != nil {
			return err
		}
		assert.Empty(t, page.Items, "events of the deleted VM were left behind")

		bystanderEvents, err := txn.ListEvents("vms", bystander.UID)
		if err != nil {
			return err
		}
		assert.Len(t, bystanderEvents, 1, "events of another VM must not be deleted")

		return nil
	}))
}
