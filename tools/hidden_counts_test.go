package tools

import (
	"reflect"
	"testing"

	"github.com/feenlace/mcp-1c/onec"
)

func TestFilterNoiseCount(t *testing.T) {
	for _, tc := range []struct {
		name     string
		catalogs []string
		want     []string
		count    int
	}{
		{"mixed", []string{"Goods", "GoodsAttachedFiles", "GoodsAttachedFiles", "ДругиеПрисоединённыеФайлы"}, []string{"Goods"}, 3},
		{"all hidden", []string{"GoodsAttachedFiles"}, []string{}, 1},
		{"empty", []string{}, []string{}, 0},
		{"none hidden", []string{"Goods"}, []string{"Goods"}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tree := map[string][]string{"Справочники": tc.catalogs, "ОбщиеКоманды": {"AttachedFiles"}}
			if got := filterNoise(tree); got != tc.count {
				t.Errorf("count = %d, want %d", got, tc.count)
			}
			if !reflect.DeepEqual(tree["Справочники"], tc.want) {
				t.Errorf("catalogs = %v, want %v", tree["Справочники"], tc.want)
			}
			if !reflect.DeepEqual(tree["ОбщиеКоманды"], []string{"AttachedFiles"}) {
				t.Errorf("other category changed: %v", tree)
			}
		})
	}
	if got := filterNoise(map[string][]string{}); got != 0 {
		t.Errorf("absent category count = %d", got)
	}
}

func TestOrphanObjectsHiddenCount(t *testing.T) {
	forest := onec.SubsystemForest{
		Subsystems: []onec.SubsystemNode{{Name: "Sales", Subsystems: []onec.SubsystemNode{
			{Name: "Retail", Content: []string{"Справочник.MemberAttachedFiles"}},
		}}},
		AllObjects: []string{
			"Справочник.Goods", "Справочник.Goods", "Catalog.LostAttachedFiles", "Catalog.LostAttachedFiles",
			"Справочник.SecondПрисоединенныеФайлы", "Справочник.MemberAttachedFiles", "ОбщаяКоманда.AttachedFiles",
		},
	}
	got, hidden := orphanObjects(forest)
	want := []string{"ОбщаяКоманда.AttachedFiles", "Справочник.Goods"}
	if !reflect.DeepEqual(got, want) || hidden != 2 {
		t.Errorf("got %v, hidden %d; want %v, hidden 2", got, hidden, want)
	}
	_, hidden = orphanObjects(onec.SubsystemForest{AllObjects: []string{"Справочник.MemberAttachedFiles"}, Subsystems: forest.Subsystems})
	if hidden != 0 {
		t.Errorf("member counted as hidden orphan: %d", hidden)
	}
	got, hidden = orphanObjects(onec.SubsystemForest{AllObjects: []string{"Справочник.OnlyAttachedFiles"}})
	if len(got) != 0 || hidden != 1 {
		t.Errorf("wholly hidden universe: got %v, hidden %d; want zero visible, one hidden", got, hidden)
	}
	got, hidden = orphanObjects(onec.SubsystemForest{})
	if len(got) != 0 || hidden != 0 {
		t.Errorf("empty universe: got %v, hidden %d; want both zero", got, hidden)
	}
}
