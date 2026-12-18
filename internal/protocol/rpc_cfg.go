package proto

import (
	"fmt"
	"strconv"
	"strings"
)

type Field struct {
	FieldType   int
	StructIndex int // 1-based; 0 = 基本类型
	Array       int // -1 len-prefixed, -2 single, >0 fixed
	FieldName   string
}

type StructT struct {
	Name   string
	Fields []Field
}

type Arg struct {
	ArtType     int
	StructIndex int
	Array       int
}

type FuncInfo struct {
	ID      int
	Name    string
	CImpl   bool
	Module  string
	ArgList []Arg
}

type RpcConfig struct {
	ClassTableNum int
	Structs       []StructT
	ServerFuncs   map[int]*FuncInfo
	ClientFuncs   map[int]*FuncInfo
}

func (c *RpcConfig) ByID(fid int) *FuncInfo {
	if f, ok := c.ServerFuncs[fid]; ok {
		return f
	}
	if f, ok := c.ClientFuncs[fid]; ok {
		return f
	}
	return nil
}

func (c *RpcConfig) ByName(name string) *FuncInfo {
	for _, f := range c.ServerFuncs {
		if f.Name == name {
			return f
		}
	}
	for _, f := range c.ClientFuncs {
		if f.Name == name {
			return f
		}
	}
	return nil
}

func (c *RpcConfig) StructByIndex(idx int) *StructT {
	if idx < 1 || idx > len(c.Structs) {
		return nil
	}
	return &c.Structs[idx-1]
}

func LoadRpcCfg(data []byte) (*RpcConfig, error) {
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	pos := 0
	next := func() (string, bool) {
		if pos >= len(lines) {
			return "", false
		}
		l := lines[pos]
		pos++
		return l, true
	}

	cfg := &RpcConfig{
		ServerFuncs: map[int]*FuncInfo{},
		ClientFuncs: map[int]*FuncInfo{},
	}

	header, ok := next()
	if !ok {
		return nil, fmt.Errorf("rpc.cfg: empty")
	}
	kv := splitKV(header)
	n, err := strconv.Atoi(kv["class_table_num"])
	if err != nil {
		return nil, fmt.Errorf("rpc.cfg: class_table_num %v", err)
	}
	cfg.ClassTableNum = n

	for i := 0; i < n; i++ {
		line, ok := next()
		if !ok {
			return nil, fmt.Errorf("rpc.cfg: short struct header %d", i)
		}
		kv = splitKV(line)
		fc, _ := strconv.Atoi(kv["field_count"])
		st := StructT{Name: kv["class_name"]}
		for j := 0; j < fc; j++ {
			fl, ok := next()
			if !ok {
				return nil, fmt.Errorf("rpc.cfg: short field %d.%d", i, j)
			}
			fk := splitKV(fl)
			ft, _ := strconv.Atoi(fk["field_type"])
			ci, _ := strconv.Atoi(fk["class_index"])
			ar, _ := strconv.Atoi(fk["array"])
			st.Fields = append(st.Fields, Field{
				FieldType: ft, StructIndex: ci + 1, Array: ar,
				FieldName: fk["field_name"],
			})
		}
		cfg.Structs = append(cfg.Structs, st)
	}

	// 实测：函数段前有 function_table_num:<n>（不是 function_count，见 embed/rpc.cfg:1521）
	fcLine, ok := next()
	if !ok {
		return nil, fmt.Errorf("rpc.cfg: no function_table_num")
	}
	kv = splitKV(fcLine)
	fn, err := strconv.Atoi(kv["function_table_num"])
	if err != nil {
		return nil, fmt.Errorf("rpc.cfg: function_table_num %v", err)
	}

	for i := 0; i < fn; i++ {
		fl, ok := next()
		if !ok {
			return nil, fmt.Errorf("rpc.cfg: short func header %d", i)
		}
		fk := splitKV(fl)
		fid, _ := strconv.Atoi(fk["function_id"])
		cimp := fk["c_imp"] == "1"
		ac, _ := strconv.Atoi(fk["arg_count"])
		fi := &FuncInfo{
			ID: fid, Name: fk["function_name"], CImpl: cimp, Module: fk["module"],
		}
		fi.ArgList = append(fi.ArgList, Arg{}) // ctx 占位
		for j := 0; j < ac; j++ {
			al, ok := next()
			if !ok {
				return nil, fmt.Errorf("rpc.cfg: short arg %d.%d", i, j)
			}
			ak := splitKV(al)
			at, _ := strconv.Atoi(ak["arg_type"])
			ci, _ := strconv.Atoi(ak["class_index"])
			ar, _ := strconv.Atoi(ak["array"])
			fi.ArgList = append(fi.ArgList, Arg{ArtType: at, StructIndex: ci + 1, Array: ar})
		}
		if strings.HasPrefix(fi.Name, "rpc_client") {
			cfg.ClientFuncs[fid] = fi
		} else {
			cfg.ServerFuncs[fid] = fi
		}
	}
	return cfg, nil
}

// splitKV 解析 "key1:v1,key2:v2,class_name=foo" 这类行。
// 已知 function_name / module / class_name 值本身不含逗号，安全按逗号切。
func splitKV(line string) map[string]string {
	out := map[string]string{}
	for _, seg := range strings.Split(line, ",") {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		if i := strings.Index(seg, "="); i > 0 && !strings.Contains(seg[:i], ":") {
			out[seg[:i]] = seg[i+1:]
			continue
		}
		if i := strings.Index(seg, ":"); i > 0 {
			out[seg[:i]] = seg[i+1:]
		}
	}
	return out
}
