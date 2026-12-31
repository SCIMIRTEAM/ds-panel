package mofangfinance

import (
	"encoding/json"
	"testing"
)

const sample2H = "香港低延迟线路  香港 2H2G-2M (折扣)  面向建站、跨境应用和低延迟访问，线路质量与业务稳定性优先。   低延迟直连  跨境访问友好  快速部署  纯净线路   参数明细    \n 处理器：2核  E5 2696V4*2   \n 内存：2G  DDR4   \n 宽带：2M \n 线路：精品CN2  建站秒开 \n 可选系统： Linux \n 限制流量： 不限制  \n 硬盘:30GSSD \n 加配置联系客服"

const sample4H = "香港低延迟线路  香港 4H4G-4M (折扣)  面向建站、跨境应用和低延迟访问，线路质量与业务稳定性优先。   参数明细   \n 处理器：4核  E5 2696V4*2   \n 内存：4G  DDR4   \n 宽带：4M \n 硬盘:50GSSD"

func TestParseDiscountSamples(t *testing.T) {
	a := Product{Name: "香港 2H2G-2M (折扣)", Description: sample2H}
	fillSpecs(&a)
	if a.CPU != 2 || a.MemoryMB != 2048 || a.DiskGB != 30 || a.BandwidthMbps != 2 {
		t.Fatalf("2H %+v", a)
	}
	b := Product{Name: "香港 4H4G-4M (折扣)", Description: sample4H}
	fillSpecs(&b)
	if b.CPU != 4 || b.MemoryMB != 4096 || b.DiskGB != 50 || b.BandwidthMbps != 4 {
		t.Fatalf("4H %+v", b)
	}
	c := Product{Name: "入门", Description: "4核 8GB 1G带宽"}
	fillSpecs(&c)
	if c.CPU != 4 || c.MemoryMB != 8192 || c.BandwidthMbps != 1000 {
		t.Fatalf("bare %+v", c)
	}
}

func TestChineseCyclesAndOptionNames(t *testing.T) {
	raw := []byte(`{
		"status": 200,
		"data": {
			"products": {
				"id": "1116",
				"name": "代理商自助开通",
				"cycle": [
					{"billingcycle": "月付", "product_price": "9.90", "setup_fee": "0"},
					{"billingcycle": "季付", "product_price": "28.00", "setup_fee": "0"},
					{"billingcycle": "半年付", "product_price": "54.00", "setup_fee": "0"},
					{"billingcycle": "年付", "product_price": "99.00", "setup_fee": "0"},
					{"billingcycle": "两年付", "product_price": "180.00", "setup_fee": "0"},
					{"billingcycle": "三年付", "product_price": "250.00", "setup_fee": "0"}
				],
				"configoptions": [
					{"id": 9, "option_name": "CPU", "option_type": 6, "sub": [{"id": 1, "option_name": "2核"}]}
				]
			}
		}
	}`)
	var top map[string]any
	if err := json.Unmarshal(raw, &top); err != nil {
		t.Fatal(err)
	}
	cfg, err := configFromProduct(findProductMap(top))
	if err != nil {
		t.Fatal(err)
	}
	p := Product{ID: "1116", Name: "代理商自助开通", Prices: map[string]int64{"月付": 1}}
	applyConfig(&p, cfg)
	p.Prices = normalizePriceMap(p.Prices)
	if p.CPU != 2 {
		t.Fatalf("cpu %d", p.CPU)
	}
	if p.Prices["monthly"] != 990 || p.Prices["quarterly"] != 2800 || p.Prices["semiannually"] != 5400 || p.Prices["annually"] != 9900 || p.Prices["biennially"] != 18000 || p.Prices["triennially"] != 25000 {
		t.Fatalf("prices %#v", p.Prices)
	}
	if _, ok := p.Prices["月付"]; ok {
		t.Fatal("chinese key leaked")
	}
}

func TestCycleObjectAndTopLevelProducts(t *testing.T) {
	raw := []byte(`{
		"status": 200,
		"products": {
			"name": "香港 2H2G-2M (折扣)",
			"description": "硬盘:30GSSD",
			"cpu": "2核",
			"memory": "2G",
			"bandwidth": "2M",
			"cycle": {"月付": {"price": "9.90"}, "年付": {"product_price": "99.00"}}
		}
	}`)
	var top map[string]any
	if err := json.Unmarshal(raw, &top); err != nil {
		t.Fatal(err)
	}
	prod := findProductMap(top)
	cfg, err := configFromProduct(prod)
	if err != nil {
		t.Fatal(err)
	}
	p := Product{Name: "香港 2H2G-2M (折扣)", Description: "硬盘:30GSSD"}
	applyConfig(&p, cfg)
	applyLooseResources(&p, prod)
	fillSpecs(&p)
	p.Prices = normalizePriceMap(p.Prices)
	if p.CPU != 2 || p.MemoryMB != 2048 || p.BandwidthMbps != 2 || p.DiskGB != 30 {
		t.Fatalf("resources %+v", p)
	}
	if p.Prices["monthly"] != 990 || p.Prices["annually"] != 9900 {
		t.Fatalf("prices %#v", p.Prices)
	}
}
