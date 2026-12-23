package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"
)

func protectionEnv(t *testing.T, dual bool, position func(side string) float64) *guardEnv {
	t.Helper()
	env := testEnv(t, `{"allow_protection_orders":true}`)
	env.dual = func(string) (bool, bool) { return dual, true }
	env.position = func(mkt, symbol, side string) (float64, bool) {
		if mkt != marketUSDM || symbol != "BTCUSDT" {
			return 0, true
		}
		return position(side), true
	}
	r := env.market.rules[marketUSDM]["BTCUSDT"]
	r.OrderTypes["STOP_MARKET"], r.OrderTypes["TAKE_PROFIT_MARKET"] = true, true
	return env
}

func protectionPlanFor(t *testing.T, env *guardEnv, raw string) (*protectionPlan, error) {
	t.Helper()
	return (&app{}).planProtection(context.Background(), env, []byte(raw), false)
}

func TestProtectionToolNameIsConsistent(t *testing.T) {
	var readName string
	for _, item := range readTools {
		if strings.Contains(item.Description, "STOP_MARKET") {
			readName = item.Name
		}
	}
	if readName != listProtectionUSDM {
		t.Fatalf("read tool name = %q, want %q", readName, listProtectionUSDM)
	}
	var m struct {
		Contributes struct {
			Connectors []struct {
				AgentTools []string `json:"agent_tools"`
			} `json:"connectors"`
		} `json:"contributes"`
	}
	if err := json.Unmarshal(authorManifest, &m); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, name := range m.Contributes.Connectors[0].AgentTools {
		if name == listProtectionUSDM {
			found = true
		}
	}
	if !found {
		t.Fatalf("manifest agent_tools does not contain %q", listProtectionUSDM)
	}
	f := newFakeBinance(t)
	f.on("GET fapi.binance.com /fapi/v1/openAlgoOrders", fixed([]algoOrderStatus{{
		AlgoID: 7, ClientAlgoID: "cid", Symbol: "BTCUSDT", OrderType: "STOP_MARKET", WorkingType: "MARK_PRICE", AlgoStatus: "NEW",
	}}))
	a := testApp(t, f, `{"trading_enabled":true,"markets":["usdm"],"symbol_whitelist":["BTCUSDT"]}`, t.TempDir())
	if _, err := a.callTool(context.Background(), listProtectionUSDM, json.RawMessage(`{"symbol":"BTCUSDT"}`)); err != nil {
		t.Fatalf("callTool does not dispatch %q: %v", listProtectionUSDM, err)
	}
}

func TestProtectionGuardsRejectUnsafeRequests(t *testing.T) {
	tests := []struct {
		name, raw, want string
	}{
		{"no position", `{"symbol":"BTCUSDT","type":"STOP_MARKET","trigger_price":"90","quantity":"0.1"}`, "持仓"},
		{"hedge direction has no matching position", `{"symbol":"BTCUSDT","position_side":"SHORT","type":"STOP_MARKET","trigger_price":"110","close_position":true}`, "持仓"},
		{"quantity over position", `{"symbol":"BTCUSDT","type":"STOP_MARKET","trigger_price":"90","quantity":"0.6"}`, "超过当前持仓"},
		{"stop on immediate side", `{"symbol":"BTCUSDT","type":"STOP_MARKET","trigger_price":"100","quantity":"0.1"}`, "立即触发"},
		{"take profit on immediate side", `{"symbol":"BTCUSDT","type":"TAKE_PROFIT_MARKET","trigger_price":"99","quantity":"0.1"}`, "立即触发"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var env *guardEnv
			switch tc.name {
			case "no position":
				env = protectionEnv(t, false, func(string) float64 { return 0 })
			case "hedge direction has no matching position":
				env = protectionEnv(t, true, func(side string) float64 {
					if side == "LONG" {
						return 0.5
					}
					return 0
				})
			default:
				env = protectionEnv(t, false, func(string) float64 { return 0.5 })
			}
			_, err := protectionPlanFor(t, env, tc.raw)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want error containing %q", err, tc.want)
			}
		})
	}
}

func TestProtectionHedgeModeRequiresClosePositionAndClosesAll(t *testing.T) {
	env := protectionEnv(t, true, func(side string) float64 {
		if side == "LONG" {
			return 0.5
		}
		return 0
	})
	if _, err := protectionPlanFor(t, env, `{"symbol":"BTCUSDT","position_side":"LONG","type":"STOP_MARKET","trigger_price":"90","quantity":"0.1"}`); err == nil || !strings.Contains(err.Error(), "close_position") {
		t.Fatalf("quantity in hedge mode got %v", err)
	}
	p, err := protectionPlanFor(t, env, `{"symbol":"BTCUSDT","position_side":"LONG","type":"TAKE_PROFIT_MARKET","trigger_price":"110","close_position":true}`)
	if err != nil {
		t.Fatal(err)
	}
	if p.Params.Get("side") != "SELL" || p.Params.Get("positionSide") != "LONG" || p.Params.Get("closePosition") != "true" || p.Params.Get("reduceOnly") != "" || p.Params.Get("quantity") != "" {
		t.Fatalf("hedge params = %v", p.Params)
	}
	env.cfg.AutoConfirmMaxUSDT = 60
	if !canAutoProtection(env, p) {
		t.Fatal("closePosition protection with a 50 USDT position should be auto-confirm eligible")
	}
}

func TestProtectionPlanUsesMarkPriceAndDisablesPriceProtect(t *testing.T) {
	env := protectionEnv(t, false, func(string) float64 { return 0.5 })
	p, err := protectionPlanFor(t, env, `{"symbol":"BTCUSDT","type":"STOP_MARKET","trigger_price":"90","quantity":"0.1"}`)
	if err != nil {
		t.Fatal(err)
	}
	if p.Params.Get("workingType") != "MARK_PRICE" || p.Params.Get("priceProtect") != "" || p.Params.Get("reduceOnly") != "true" {
		t.Fatalf("protection params = %v", p.Params)
	}
}

func TestProtectionAutoConfirmRechecksAndDoesNotCount(t *testing.T) {
	f := newFakeBinance(t)
	f.on("POST fapi.binance.com /fapi/v1/algoOrder", func(q url.Values) (int, any) {
		if q.Get("priceProtect") != "" || q.Get("workingType") != "MARK_PRICE" || q.Get("reduceOnly") != "true" {
			t.Errorf("unsafe algo params: %v", q)
		}
		return 200, algoOrderStatus{AlgoID: 9001, ClientAlgoID: q.Get("clientAlgoId"), Symbol: "BTCUSDT", OrderType: q.Get("type"), AlgoStatus: "NEW", TriggerPrice: q.Get("triggerPrice"), WorkingType: q.Get("workingType")}
	})
	a := testApp(t, f, `{"trading_enabled":true,"markets":["usdm"],"symbol_whitelist":["BTCUSDT"],"allow_protection_orders":true,"auto_confirm_max_usdt":60}`, t.TempDir())
	args := `{"symbol":"BTCUSDT","type":"STOP_MARKET","trigger_price":"90","quantity":"0.5"}`
	token, err := describeAuto(a, placeProtectionUSDM, args)
	if err != nil || token == "" {
		t.Fatalf("eligible protection did not receive a grant: %v", err)
	}
	out, err := executeAuto(a, placeProtectionUSDM, args, "protection-auto", token)
	if err != nil || !strings.Contains(out["text"].(string), "已挂保护单") {
		t.Fatalf("auto protection placement: %v %v", out, err)
	}
	if got := f.seen("POST fapi.binance.com /fapi/v1/algoOrder"); got != 1 {
		t.Fatalf("algo order writes = %d, want 1", got)
	}
	if used, orders := a.ledger.usage(a.cfg.dayKey(time.Now())); used != 0 || orders != 0 {
		t.Fatalf("protection order counted toward allowance: used=%v orders=%d", used, orders)
	}
	token, err = describeAuto(a, placeProtectionUSDM, args)
	if err != nil || token == "" {
		t.Fatalf("drift test did not receive a grant: %v", err)
	}
	f.on("GET fapi.binance.com /fapi/v1/premiumIndex", fixed(map[string]string{"symbol": "BTCUSDT", "markPrice": "200"}))
	if _, err := executeAuto(a, placeProtectionUSDM, args, "protection-drift", token); err == nil || !strings.Contains(err.Error(), "免确认") {
		t.Fatalf("execution did not recheck fresh protection notional: %v", err)
	}
	if got := f.seen("POST fapi.binance.com /fapi/v1/algoOrder"); got != 1 {
		t.Fatalf("drifted protection reached Binance: %d writes", got)
	}
	a.cfg.AutoConfirmMaxUSDT = 40
	if token, err := describeAuto(a, placeProtectionUSDM, args); err != nil || token != "" {
		t.Fatalf("over-cap protection should fall back to phone confirmation: token=%q err=%v", token, err)
	}
}

func TestProtectionPlaceListCancelStopAndTakeProfit(t *testing.T) {
	f := newFakeBinance(t)
	var nextID int64 = 100
	f.on("POST fapi.binance.com /fapi/v1/algoOrder", func(q url.Values) (int, any) {
		nextID++
		return 200, algoOrderStatus{AlgoID: nextID, ClientAlgoID: q.Get("clientAlgoId"), Symbol: q.Get("symbol"), OrderType: q.Get("type"), AlgoStatus: "NEW", TriggerPrice: q.Get("triggerPrice"), WorkingType: q.Get("workingType")}
	})
	f.on("GET fapi.binance.com /fapi/v1/openAlgoOrders", fixed([]algoOrderStatus{
		{AlgoID: 101, ClientAlgoID: "stop", Symbol: "BTCUSDT", OrderType: "STOP_MARKET", AlgoStatus: "NEW", TriggerPrice: "90", WorkingType: "MARK_PRICE"},
		{AlgoID: 102, ClientAlgoID: "take", Symbol: "BTCUSDT", OrderType: "TAKE_PROFIT_MARKET", AlgoStatus: "NEW", TriggerPrice: "110", WorkingType: "MARK_PRICE"},
	}))
	f.on("DELETE fapi.binance.com /fapi/v1/algoOrder", fixed(algoOrderStatus{AlgoID: 101, Symbol: "BTCUSDT", OrderType: "STOP_MARKET", AlgoStatus: "CANCELED"}))
	a := testApp(t, f, `{"trading_enabled":true,"markets":["usdm"],"symbol_whitelist":["BTCUSDT"],"allow_protection_orders":true}`, t.TempDir())
	for _, tc := range []struct {
		id, typ, price string
	}{
		{"protection-stop", "STOP_MARKET", "90"},
		{"protection-take", "TAKE_PROFIT_MARKET", "110"},
	} {
		args := json.RawMessage(`{"symbol":"BTCUSDT","type":"` + tc.typ + `","trigger_price":"` + tc.price + `","quantity":"0.1"}`)
		if _, err := a.do(context.Background(), tc.id, placeProtectionUSDM, args); err != nil {
			t.Fatalf("place %s: %v", tc.typ, err)
		}
	}
	list, err := a.callTool(context.Background(), listProtectionUSDM, json.RawMessage(`{"symbol":"BTCUSDT"}`))
	if err != nil || !strings.Contains(list, "STOP_MARKET") || !strings.Contains(list, "TAKE_PROFIT_MARKET") {
		t.Fatalf("list protections: %v %s", err, list)
	}
	if _, err := a.do(context.Background(), "protection-cancel", cancelProtectionUSDM, json.RawMessage(`{"symbol":"BTCUSDT","algo_id":101}`)); err != nil {
		t.Fatalf("cancel protection: %v", err)
	}
	if f.seen("POST fapi.binance.com /fapi/v1/algoOrder") != 2 || f.seen("DELETE fapi.binance.com /fapi/v1/algoOrder") != 1 {
		t.Fatalf("protection writes = post %d delete %d", f.seen("POST fapi.binance.com /fapi/v1/algoOrder"), f.seen("DELETE fapi.binance.com /fapi/v1/algoOrder"))
	}
}

func TestProtectionAutoCancelVerifiesAlgoType(t *testing.T) {
	f := newFakeBinance(t)
	f.on("GET fapi.binance.com /fapi/v1/algoOrder", fixed(algoOrderStatus{AlgoID: 77, ClientAlgoID: "algo-cid", Symbol: "BTCUSDT", OrderType: "STOP_MARKET", Quantity: "0.5", AlgoStatus: "NEW", WorkingType: "MARK_PRICE"}))
	f.on("DELETE fapi.binance.com /fapi/v1/algoOrder", fixed(algoOrderStatus{AlgoID: 77, ClientAlgoID: "algo-cid", Symbol: "BTCUSDT", OrderType: "STOP_MARKET", AlgoStatus: "CANCELED"}))
	a := testApp(t, f, `{"trading_enabled":true,"markets":["usdm"],"symbol_whitelist":["BTCUSDT"],"allow_protection_orders":true,"auto_confirm_max_usdt":60}`, t.TempDir())
	args := `{"symbol":"BTCUSDT","algo_id":77}`
	token, err := describeAuto(a, cancelProtectionUSDM, args)
	if err != nil || token == "" {
		t.Fatalf("verified protection cancel did not receive a grant: %v", err)
	}
	if _, err := executeAuto(a, cancelProtectionUSDM, args, "protection-cancel", token); err != nil {
		t.Fatal(err)
	}
	if f.seen("DELETE fapi.binance.com /fapi/v1/algoOrder") != 1 || f.seen("GET fapi.binance.com /fapi/v1/order") != 0 {
		t.Fatalf("cancel used wrong endpoints: requests=%v", f.requests)
	}
	f.on("GET fapi.binance.com /fapi/v1/algoOrder", fixed(algoOrderStatus{AlgoID: 78, Symbol: "BTCUSDT", OrderType: "LIMIT", Quantity: "0.1", AlgoStatus: "NEW"}))
	if token, err := describeAuto(a, cancelProtectionUSDM, `{"symbol":"BTCUSDT","algo_id":78}`); err != nil || token != "" {
		t.Fatalf("non-protection algo received auto-confirm: token=%q err=%v", token, err)
	}
}

func TestProtectionUnknownOutcomeNeverResubmitsAndOnlyExactNotFoundIsAbsent(t *testing.T) {
	oldGap := resolveGap
	resolveGap = time.Millisecond
	t.Cleanup(func() { resolveGap = oldGap })
	f := newFakeBinance(t)
	f.on("POST fapi.binance.com /fapi/v1/algoOrder", func(url.Values) (int, any) { return 502, map[string]any{"msg": "gateway"} })
	f.on("GET fapi.binance.com /fapi/v1/algoOrder", func(url.Values) (int, any) { return 500, map[string]any{"code": -1007, "msg": "timeout"} })
	a := testApp(t, f, `{"trading_enabled":true,"markets":["usdm"],"symbol_whitelist":["BTCUSDT"],"allow_protection_orders":true}`, t.TempDir())
	args := json.RawMessage(`{"symbol":"BTCUSDT","type":"STOP_MARKET","trigger_price":"90","quantity":"0.5"}`)
	r, err := a.do(context.Background(), "protection-unknown", placeProtectionUSDM, args)
	if err != nil || !strings.Contains(r["text"].(string), "结果不明") {
		t.Fatalf("unknown protection outcome: %v %v", r, err)
	}
	if _, _ = a.do(context.Background(), "protection-unknown", placeProtectionUSDM, args); f.seen("POST fapi.binance.com /fapi/v1/algoOrder") != 1 {
		t.Fatal("unknown protection request was submitted again")
	}
	f.on("GET fapi.binance.com /fapi/v1/algoOrder", func(url.Values) (int, any) { return 400, map[string]any{"code": -1003, "msg": "different error"} })
	if _, verdict := a.resolveUnknownAlgo(context.Background(), "BTCUSDT", "cid"); verdict != verdictUnknown {
		t.Fatalf("non--2013 query was treated as absent: %v", verdict)
	}
	f.on("GET fapi.binance.com /fapi/v1/algoOrder", func(url.Values) (int, any) { return 400, map[string]any{"code": -2013, "msg": "Order does not exist."} })
	if _, verdict := a.resolveUnknownAlgo(context.Background(), "BTCUSDT", "cid"); verdict != verdictAbsent {
		t.Fatalf("exact -2013 query was not treated as absent after two checks: %v", verdict)
	}
}

func TestFollowOrdersUsesAlgoEndpointAndUpdatesTerminalStates(t *testing.T) {
	f := newFakeBinance(t)
	f.on("GET fapi.binance.com /fapi/v1/algoOrder", func(q url.Values) (int, any) {
		status := map[string]string{"11": "TRIGGERED", "12": "EXPIRED", "13": "CANCELED"}[q.Get("algoId")]
		return 200, algoOrderStatus{AlgoID: int64(floatOf(q.Get("algoId"))), Symbol: "BTCUSDT", OrderType: "STOP_MARKET", AlgoStatus: status, TriggerPrice: "90", WorkingType: "MARK_PRICE"}
	})
	a := testApp(t, f, `{"trading_enabled":true,"markets":["usdm"],"symbol_whitelist":["BTCUSDT"],"allow_protection_orders":true}`, t.TempDir())
	now := time.Now()
	_ = a.ledger.update(func(s *ledgerState) error {
		for _, id := range []int64{11, 12, 13} {
			savePlacedOrder(s, placedOrder{Market: marketUSDM, Symbol: "BTCUSDT", Algo: true, AlgoID: id, ClientID: fmt.Sprintf("algo-%d", id), Type: "STOP_MARKET", Status: "NEW", At: now, RequestID: fmt.Sprintf("request-%d", id)})
		}
		return nil
	})
	a.followOrders(context.Background(), now.Add(time.Minute))
	s := a.ledger.snapshot()
	got := map[int64]string{}
	for _, o := range s.Placed {
		got[o.AlgoID] = o.Status
	}
	if got[11] != "TRIGGERED" || got[12] != "EXPIRED" || got[13] != "CANCELED" {
		t.Fatalf("algo ledger statuses = %v", got)
	}
	if f.seen("GET fapi.binance.com /fapi/v1/order") != 0 {
		t.Fatal("algo ledger entry was sent to ordinary order endpoint")
	}
}

func TestProtectionLedgerDoesNotCarryAllowanceAndFormatUsesWorkingType(t *testing.T) {
	l, _ := openLedger("")
	_ = l.update(func(s *ledgerState) error {
		l.roll("2026-01-01")
		s.Placed = append(s.Placed, placedOrder{Algo: true, Counts: true, Notional: 100, Status: "NEW"}, placedOrder{Counts: true, Notional: 25, Status: "NEW"})
		return nil
	})
	if used, _ := l.usage("2026-01-02"); used != 25 {
		t.Fatalf("algo protection carried allowance: %v", used)
	}
	out := formatAlgoOrder(algoOrderStatus{Symbol: "BTCUSDT", AlgoID: 1, OrderType: "STOP_MARKET", TriggerPrice: "90", WorkingType: "CONTRACT_PRICE"})
	if !strings.Contains(out, "trigger 90 CONTRACT_PRICE") || strings.Contains(out, "trigger 90 MARK_PRICE") {
		t.Fatalf("formatAlgoOrder ignored workingType: %s", out)
	}
}
