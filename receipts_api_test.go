package main

// 小票入库 API（v2.16）测试：助手识别照片后经机器接口入库。
// 夹具全是虚构数据（Riverton #456、货号 9000001/9000002）。

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"
)

const fakeReceiptJSON = `{
	"store":"RIVERTON","store_no":"456","purchased_at":"2026-09-12 14:25",
	"terminal_no":"6","transaction_no":"487",
	"subtotal_cents":2300,"tax_cents":0,"total_cents":2300,"item_count":3,
	"items":[
		{"item_no":"9000001","name":"TEST JUICE","qty":2,"unit_price_cents":1000,"discount_cents":100,"taxable":false,"category":"乳制品/饮品"},
		{"item_no":"9000002","name":"TEST BREAD","qty":1,"unit_price_cents":500,"discount_cents":0,"taxable":false,"category":"烘焙/干货"}
	]}`

func TestReceiptsAPIAuthAndCreate(t *testing.T) {
	app := testAPIApp(t, testAPIToken)

	rec := doAPI(t, app, "POST", "/api/receipts", fakeReceiptJSON, "")
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("缺 token 应返回 401，实际 %d", rec.Code)
	}

	rec = doAPI(t, app, "POST", "/api/receipts", fakeReceiptJSON, testAPIToken)
	if rec.Code != http.StatusCreated {
		t.Fatalf("入库应返回 201，实际 %d：%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || resp.ID == "" {
		t.Fatalf("响应应带小票 id，实际 %s err=%v", rec.Body.String(), err)
	}
	got, err := app.store.GetReceipt(resp.ID)
	if err != nil || got.TotalCents != 2300 || got.SavingsCents != 200 {
		t.Errorf("入库小票总计/立减应为 2300/200，实际 %+v err=%v", got, err)
	}

	// 同一张再写一次：判重 409，不重复入库
	rec = doAPI(t, app, "POST", "/api/receipts", fakeReceiptJSON, testAPIToken)
	if rec.Code != http.StatusConflict {
		t.Errorf("重复小票应返回 409，实际 %d：%s", rec.Code, rec.Body.String())
	}
}

func TestReceiptsAPIReconcileRejects(t *testing.T) {
	app := testAPIApp(t, testAPIToken)
	// 总计写错（2300 写成 2400）：对账不通过，拒绝入库
	bad := `{"store":"RIVERTON","store_no":"456","purchased_at":"2026-09-12 14:25",
		"subtotal_cents":2300,"tax_cents":0,"total_cents":2400,"item_count":3,
		"items":[{"item_no":"9000001","name":"TEST JUICE","qty":2,"unit_price_cents":1000,"discount_cents":100},
		         {"item_no":"9000002","name":"TEST BREAD","qty":1,"unit_price_cents":500,"discount_cents":0}]}`
	rec := doAPI(t, app, "POST", "/api/receipts", bad, testAPIToken)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("对账不通过应返回 400，实际 %d：%s", rec.Code, rec.Body.String())
	}
}

func TestRenumberItemAPI(t *testing.T) {
	app := testAPIApp(t, testAPIToken)
	// 先以读错的货号入库，再改成正确货号
	rec := doAPI(t, app, "POST", "/api/receipts", fakeReceiptJSON, testAPIToken)
	if rec.Code != http.StatusCreated {
		t.Fatalf("入库应返回 201，实际 %d：%s", rec.Code, rec.Body.String())
	}
	rec = doAPI(t, app, "POST", "/api/items/renumber",
		`{"from":"9000001","to":"9000009"}`, testAPIToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("改货号应返回 200，实际 %d：%s", rec.Code, rec.Body.String())
	}
	purchases, err := app.store.GetItemPurchases("9000009")
	if err != nil || len(purchases) != 1 {
		t.Errorf("改后 9000009 应有 1 次购买记录，实际 %d err=%v", len(purchases), err)
	}
	purchases, _ = app.store.GetItemPurchases("9000001")
	if len(purchases) != 0 {
		t.Errorf("改后 9000001 不应再有购买记录，实际 %d", len(purchases))
	}
}

func TestReceiptPhotoUploadAPI(t *testing.T) {
	app := testAPIApp(t, testAPIToken)
	rec := doAPI(t, app, "POST", "/api/receipts", fakeReceiptJSON, testAPIToken)
	if rec.Code != http.StatusCreated {
		t.Fatalf("入库应返回 201，实际 %d：%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	// 最小 JPEG 文件头 + 填充
	jpeg := append([]byte{0xFF, 0xD8, 0xFF, 0xE0}, make([]byte, 100)...)
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("photo", "receipt.jpg")
	fw.Write(jpeg)
	mw.Close()
	req := httptest.NewRequest("POST", "/api/receipts/"+resp.ID+"/photo", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+testAPIToken)
	out := httptest.NewRecorder()
	app.routes().ServeHTTP(out, req)
	if out.Code != http.StatusOK {
		t.Fatalf("传照片应返回 200，实际 %d：%s", out.Code, out.Body.String())
	}
	got, err := app.store.GetReceipt(resp.ID)
	if err != nil || !got.HasPhoto || got.PhotoIsPDF {
		t.Errorf("小票应挂上照片，实际 has_photo=%v is_pdf=%v err=%v", got.HasPhoto, got.PhotoIsPDF, err)
	}
	// 非图片应被拒绝
	buf.Reset()
	mw = multipart.NewWriter(&buf)
	fw, _ = mw.CreateFormFile("photo", "x.txt")
	fw.Write([]byte("not an image"))
	mw.Close()
	req = httptest.NewRequest("POST", "/api/receipts/"+resp.ID+"/photo", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+testAPIToken)
	out = httptest.NewRecorder()
	app.routes().ServeHTTP(out, req)
	if out.Code != http.StatusBadRequest {
		t.Errorf("非图片应返回 400，实际 %d", out.Code)
	}
}
