package apitypes

import "testing"

func TestScionRoomTypeSharesUnreadNotifications(t *testing.T) {
	for _, tc := range []struct {
		name   string
		room   Room
		mode   RoomType
		unread bool
	}{
		{"Scion", Room{Type: RoomTypeScion, ScionRepository: "acme/demo"}, RoomTypeScion, true},
		{"roundtable", Room{Type: RoomTypeAutonomous}, RoomTypeAutonomous, true},
		{"hosted Scion plan", Room{Type: RoomTypeOnDemand, ScionRepository: "acme/demo"}, RoomTypeOnDemand, false},
		{"direct Scion chat", Room{IsDirect: true, ScionRepository: "acme/demo"}, RoomTypeFree, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.room.IsScion() != (tc.mode == RoomTypeScion) ||
				tc.room.IsAutonomous() != (tc.mode == RoomTypeAutonomous) || tc.room.UsesUnreadNotifications() != tc.unread {
				t.Fatalf("wrong mode routing: %+v", tc.room)
			}
		})
	}
}
