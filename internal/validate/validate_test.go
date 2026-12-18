package validate

import "testing"

func TestInt32BoundsAndTypes(t *testing.T) {
	args := []interface{}{int32(5)}
	if v, err := Int32(args, 0, 1, 10); err != nil || v != 5 {
		t.Fatalf("Int32 want 5,nil got %v,%v", v, err)
	}
	if _, err := Int32(args, 0, 6, 10); err == nil {
		t.Fatal("out of range should fail")
	}
	if _, err := Int32(args, 0, minInt32, maxInt32); err != nil {
		t.Fatalf("full int32 range should pass: %v", err)
	}
	if _, err := Int32([]interface{}{"5"}, 0, 0, 10); err == nil {
		t.Fatal("string as int32 should fail")
	}
	if _, err := Int32(nil, 0, 0, 10); err == nil {
		t.Fatal("missing arg should fail")
	}
}

func TestUint64AndString(t *testing.T) {
	if v, err := Uint64([]interface{}{uint64(7)}, 0, 1, 100); err != nil || v != 7 {
		t.Fatalf("Uint64 want 7,nil got %v,%v", v, err)
	}
	if _, err := Uint64([]interface{}{int32(7)}, 0, 0, 100); err == nil {
		t.Fatal("int32 as uint64 should fail")
	}
	if v, err := Uint64Wire([]interface{}{int32(7)}, 0, 1, 100); err != nil || v != 7 {
		t.Fatalf("Uint64Wire int32 got %v,%v", v, err)
	}
	if _, err := Uint64Wire([]interface{}{int32(-1)}, 0, 1, 100); err == nil {
		t.Fatal("Uint64Wire negative should fail")
	}
	if _, err := Uint64Wire([]interface{}{"7"}, 0, 1, 100); err == nil {
		t.Fatal("Uint64Wire string should fail")
	}
	if _, err := String([]interface{}{"abcdef"}, 0, 3); err == nil {
		t.Fatal("too long string should fail")
	}
	if s, err := String([]interface{}{"abc"}, 0, 3); err != nil || s != "abc" {
		t.Fatalf("String want abc,nil got %q,%v", s, err)
	}
}

func TestMapAndFields(t *testing.T) {
	m := map[string]interface{}{
		"iItemId": int32(10),
		"pos_to":  map[string]interface{}{"iBag": int32(1), "iPos": int32(2)},
		"name":    "ok",
	}
	if v, err := FieldInt32(m, "iItemId", 1, 100); err != nil || v != 10 {
		t.Fatalf("FieldInt32 got %v,%v", v, err)
	}
	if _, err := FieldInt32(m, "iItemId", 11, 100); err == nil {
		t.Fatal("field out of range should fail")
	}
	if _, err := FieldInt32(m, "missing", 0, 1); err == nil {
		t.Fatal("missing field should fail")
	}
	sub, err := FieldMap(m, "pos_to")
	if err != nil {
		t.Fatalf("FieldMap: %v", err)
	}
	if v, err := FieldInt32(sub, "iPos", 1, 4); err != nil || v != 2 {
		t.Fatalf("nested FieldInt32 got %v,%v", v, err)
	}
	if s, err := FieldString(m, "name", 5); err != nil || s != "ok" {
		t.Fatalf("FieldString got %q,%v", s, err)
	}
	if _, err := Map([]interface{}{"x"}, 0); err == nil {
		t.Fatal("Map on string should fail")
	}
	if err := Enum(2, 1, 2); err != nil {
		t.Fatalf("Enum should pass: %v", err)
	}
	if err := Enum(3, 1, 2); err == nil {
		t.Fatal("Enum should fail")
	}
	if err := ArgCount([]interface{}{int32(1)}, 1, 2); err != nil {
		t.Fatalf("ArgCount valid: %v", err)
	}
	if err := ArgCount(nil, 1, 2); err == nil {
		t.Fatal("ArgCount nil should fail")
	}
}
