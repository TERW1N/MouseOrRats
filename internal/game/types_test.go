package game

import (
	"encoding/json"
	"testing"
)

func TestVisibleTrapOmittedActiveDefaultsTrue(t *testing.T) {
	var omitted, explicitTrue, explicitFalse VisibleTrap
	if err := json.Unmarshal([]byte(`{"position":[590,688],"type":"ball","facing":"left"}`), &omitted); err != nil {
		t.Fatal(err)
	}
	if !omitted.Active || omitted.Position != (Point{590, 688}) || omitted.Facing != Left {
		t.Fatalf("omitted active decoded as %+v, want Active=true", omitted)
	}
	if err := json.Unmarshal([]byte(`{"position":[1,2],"type":"ball","facing":"right","active":true}`), &explicitTrue); err != nil {
		t.Fatal(err)
	}
	if !explicitTrue.Active {
		t.Fatalf("explicit true decoded as false")
	}
	if err := json.Unmarshal([]byte(`{"position":[1,2],"type":"ball","facing":"right","active":false}`), &explicitFalse); err != nil {
		t.Fatal(err)
	}
	if explicitFalse.Active {
		t.Fatalf("explicit false decoded as true")
	}
}
