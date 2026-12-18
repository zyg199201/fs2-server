package proto

import (
	"fmt"
)

const (
	TpyInt32  = 0
	TpyString = 1
	TpyBuffer = 5
)

// PackCall 把 values 按 fid 的 arg_list 打包，返回 FPacket。
func PackCall(cfg *RpcConfig, fid int, values []interface{}) (*FPacket, error) {
	fi := cfg.ByID(fid)
	if fi == nil {
		return nil, fmt.Errorf("pack: unknown fid %d", fid)
	}
	pak := NewFPacket(uint32(fid))
	// arg_list[0] ctx 占位; arg_list[1] 跳过; 有效 arg_list[2..]
	if len(values) != len(fi.ArgList)-2 {
		return nil, fmt.Errorf("pack fid=%d: values=%d want=%d",
			fid, len(values), len(fi.ArgList)-2)
	}
	for i := 2; i < len(fi.ArgList); i++ {
		a := fi.ArgList[i]
		v := values[i-2]
		if a.StructIndex != 0 {
			if err := packStruct(pak, v, a.StructIndex, a.Array, cfg); err != nil {
				return nil, err
			}
		} else {
			if err := packBasetype(pak, v, a.ArtType, a.Array); err != nil {
				return nil, err
			}
		}
	}
	return pak, nil
}

func packBasetype(pak *FPacket, v interface{}, ftype, array int) error {
	switch array {
	case -1:
		switch val := v.(type) {
		case []interface{}:
			pak.PushInt32(int32(len(val)))
		case []int32:
			pak.PushInt32(int32(len(val)))
		default:
			return fmt.Errorf("basetype array len-prefixed needs slice, got %T", v)
		}
	case -2:
		v = []interface{}{v}
	}
	for _, item := range toSlice(v) {
		switch ftype {
		case TpyInt32:
			n, ok := asInt32(item)
			if !ok {
				return fmt.Errorf("basetype int32: bad %T", item)
			}
			pak.PushInt32(n)
		case TpyString:
			s, _ := item.(string)
			pak.PushString(s)
		case TpyBuffer:
			b, ok := item.([]byte)
			if !ok {
				b = []byte(fmt.Sprintf("%v", item))
			}
			pak.PushBuffer(b)
		default:
			return fmt.Errorf("basetype unknown type %d", ftype)
		}
	}
	return nil
}

func packStruct(pak *FPacket, v interface{}, stIdx, array int, cfg *RpcConfig) error {
	st := cfg.StructByIndex(stIdx)
	if st == nil {
		return fmt.Errorf("struct idx %d missing", stIdx)
	}
	switch array {
	case -1:
		items := toSlice(v)
		pak.PushInt32(int32(len(items)))
		v = items
	case -2:
		v = []interface{}{v}
	}
	for _, item := range toSlice(v) {
		for _, f := range st.Fields {
			var fv interface{}
			switch m := item.(type) {
			case map[string]interface{}:
				fv = m[f.FieldName]
			default:
				return fmt.Errorf("struct pack expects map, got %T", item)
			}
			if fv == nil {
				if f.FieldType == TpyInt32 {
					fv = int32(0)
				} else {
					fv = ""
				}
			}
			if f.StructIndex != 0 {
				if err := packStruct(pak, fv, f.StructIndex, f.Array, cfg); err != nil {
					return err
				}
			} else {
				if err := packBasetype(pak, fv, f.FieldType, f.Array); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func UnpackCall(cfg *RpcConfig, fid int, pak *FPacket) ([]interface{}, error) {
	fi := cfg.ByID(fid)
	if fi == nil {
		return nil, fmt.Errorf("unpack: unknown fid %d", fid)
	}
	out := make([]interface{}, 0, len(fi.ArgList)-2)
	for i := 2; i < len(fi.ArgList); i++ {
		a := fi.ArgList[i]
		if a.StructIndex != 0 {
			v, err := unpackStruct(pak, a.StructIndex, a.Array, cfg)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		} else {
			v, err := unpackBasetype(pak, a.ArtType, a.Array)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
	}
	return out, nil
}

func unpackBasetype(pak *FPacket, ftype, array int) (interface{}, error) {
	var count int
	switch array {
	case -2:
		count = 1
	case -1:
		n, err := pak.ReadInt32()
		if err != nil {
			return nil, err
		}
		if n < 0 {
			return nil, fmt.Errorf("unpack: negative length %d", n)
		}
		if n > 1<<20 {
			return nil, fmt.Errorf("unpack: length %d exceeds cap 1 MiB", n)
		}
		count = int(n)
	default:
		count = array
	}
	items := make([]interface{}, 0, count)
	for i := 0; i < count; i++ {
		switch ftype {
		case TpyInt32:
			v, err := pak.ReadInt32()
			if err != nil {
				return nil, err
			}
			items = append(items, v)
		case TpyString:
			s, err := pak.ReadString()
			if err != nil {
				return nil, err
			}
			items = append(items, s)
		case TpyBuffer:
			b, err := pak.ReadBuffer()
			if err != nil {
				return nil, err
			}
			items = append(items, b)
		default:
			return nil, fmt.Errorf("basetype unknown %d", ftype)
		}
	}
	if array == -2 {
		return items[0], nil
	}
	return items, nil
}

func unpackStruct(pak *FPacket, stIdx, array int, cfg *RpcConfig) (interface{}, error) {
	st := cfg.StructByIndex(stIdx)
	if st == nil {
		return nil, fmt.Errorf("struct idx %d missing", stIdx)
	}
	var count int
	switch array {
	case -2:
		count = 1
	case -1:
		n, err := pak.ReadInt32()
		if err != nil {
			return nil, err
		}
		if n < 0 {
			return nil, fmt.Errorf("unpack: negative length %d", n)
		}
		if n > 1<<20 {
			return nil, fmt.Errorf("unpack: length %d exceeds cap 1 MiB", n)
		}
		count = int(n)
	default:
		count = array
	}
	items := make([]interface{}, 0, count)
	for i := 0; i < count; i++ {
		m := map[string]interface{}{}
		for _, f := range st.Fields {
			if f.StructIndex != 0 {
				v, err := unpackStruct(pak, f.StructIndex, f.Array, cfg)
				if err != nil {
					return nil, err
				}
				m[f.FieldName] = v
			} else {
				v, err := unpackBasetype(pak, f.FieldType, f.Array)
				if err != nil {
					return nil, err
				}
				m[f.FieldName] = v
			}
		}
		items = append(items, m)
	}
	if array == -2 {
		return items[0], nil
	}
	return items, nil
}

// toSlice 把单个值统一转为 []interface{}。
func toSlice(v interface{}) []interface{} {
	switch s := v.(type) {
	case []interface{}:
		return s
	case []int32:
		out := make([]interface{}, len(s))
		for i, x := range s {
			out[i] = x
		}
		return out
	case []byte:
		return []interface{}{s}
	case map[string]interface{}:
		return []interface{}{s}
	default:
		return []interface{}{v}
	}
}

func asInt32(v interface{}) (int32, bool) {
	switch n := v.(type) {
	case int32:
		return n, true
	case int:
		return int32(n), true
	case int64:
		return int32(n), true
	case uint32:
		return int32(n), true
	}
	return 0, false
}
