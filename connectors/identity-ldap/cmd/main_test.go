package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
)

const (
	testUserDN  = "uid=alice,ou=people,dc=example,dc=org"
	testGroupDN = "cn=admins,ou=groups,dc=example,dc=org"
)

type fakeLDAP struct {
	ln net.Listener

	mu            sync.Mutex
	bindPasswords []string
	searchCount   int
	deleteCount   int
	bindFail      bool
	searchFail    bool
	deleteFail    bool
	findMissing   bool
	userMissing   bool
	groupMissing  bool
}

func (f *fakeLDAP) url() string {
	return "ldap://" + f.ln.Addr().String()
}

func (f *fakeLDAP) set(configure func(f *fakeLDAP)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	configure(f)
}

func (f *fakeLDAP) snapshot() fakeLDAP {
	f.mu.Lock()
	defer f.mu.Unlock()
	return fakeLDAP{
		bindPasswords: append([]string(nil), f.bindPasswords...),
		searchCount:   f.searchCount,
		deleteCount:   f.deleteCount,
		bindFail:      f.bindFail,
		searchFail:    f.searchFail,
		deleteFail:    f.deleteFail,
		findMissing:   f.findMissing,
		userMissing:   f.userMissing,
		groupMissing:  f.groupMissing,
	}
}

func newFakeLDAP(t *testing.T) *fakeLDAP {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	f := &fakeLDAP{ln: ln}
	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go f.serve(conn)
		}
	}()
	return f
}

func (f *fakeLDAP) serve(conn net.Conn) {
	defer conn.Close()
	reader := bufio.NewReader(conn)
	for {
		raw, body, err := readLDAPMessage(reader)
		if err != nil {
			return
		}
		messageID := int(body[2])
		opTag := body[2+int(body[1])]

		switch opTag {
		case 0x60:
			code := 0
			f.mu.Lock()
			f.bindPasswords = append(f.bindPasswords, bindPassword(raw))
			if f.bindFail || bytes.Contains(raw, []byte("wrong")) {
				code = 49
			}
			f.mu.Unlock()
			if _, err := conn.Write(ldapResultMessage(messageID, 0x61, code)); err != nil {
				return
			}
		case 0x63:
			f.mu.Lock()
			f.searchCount++
			state := fakeLDAP{
				searchFail:   f.searchFail,
				findMissing:  f.findMissing,
				userMissing:  f.userMissing,
				groupMissing: f.groupMissing,
			}
			f.mu.Unlock()

			response := state.searchResponse(messageID, body)
			if _, err := conn.Write(response); err != nil {
				return
			}
		case 0x4a:
			f.mu.Lock()
			f.deleteCount++
			code := 0
			if f.deleteFail {
				code = 53
			}
			f.mu.Unlock()
			if _, err := conn.Write(ldapResultMessage(messageID, 0x6b, code)); err != nil {
				return
			}
		default:
			return
		}
	}
}

type ldapSearch struct {
	base    string
	scope   int
	present bool
	values  []string
}

func parseSearchRequest(body []byte) ldapSearch {
	_, _, rest, ok := nextTLV(body)
	if !ok {
		return ldapSearch{}
	}
	_, content, _, ok := nextTLV(rest)
	if !ok {
		return ldapSearch{}
	}
	var fields [][]byte
	var tags []byte
	for len(content) > 0 {
		tag, value, remaining, ok := nextTLV(content)
		if !ok {
			break
		}
		tags = append(tags, tag)
		fields = append(fields, value)
		content = remaining
	}
	if len(fields) < 7 {
		return ldapSearch{}
	}
	search := ldapSearch{base: string(fields[0])}
	if len(fields[1]) > 0 {
		search.scope = int(fields[1][0])
	}
	if tags[6] == 0x87 {
		search.present = true
		search.values = append(search.values, string(fields[6]))
	} else {
		walkFilter(fields[6], &search)
	}
	return search
}

func walkFilter(content []byte, search *ldapSearch) {
	for len(content) > 0 {
		tag, value, rest, ok := nextTLV(content)
		if !ok {
			return
		}
		content = rest
		if tag == 0x87 {
			search.present = true
			search.values = append(search.values, string(value))
			continue
		}
		if tag == 0x04 {
			search.values = append(search.values, string(value))
			continue
		}
		walkFilter(value, search)
	}
}

func nextTLV(data []byte) (byte, []byte, []byte, bool) {
	if len(data) < 2 {
		return 0, nil, nil, false
	}
	tag := data[0]
	lengthByte := data[1]
	offset := 2
	length := int(lengthByte)
	if lengthByte&0x80 != 0 {
		count := int(lengthByte & 0x7f)
		if count == 0 || len(data) < 2+count {
			return 0, nil, nil, false
		}
		length = 0
		for i := 0; i < count; i++ {
			length = length<<8 | int(data[2+i])
		}
		offset += count
	}
	if length < 0 || len(data) < offset+length {
		return 0, nil, nil, false
	}
	return tag, data[offset : offset+length], data[offset+length:], true
}

func (f *fakeLDAP) searchResponse(messageID int, body []byte) []byte {
	if f.searchFail {
		return ldapResultMessage(messageID, 0x65, 50)
	}

	search := parseSearchRequest(body)
	has := func(value string) bool {
		for _, candidate := range search.values {
			if candidate == value {
				return true
			}
		}
		return false
	}

	var entries [][]byte
	switch {
	case has("memberOf"):
		entries = append(entries,
			searchEntry(messageID, "cn=admins,ou=groups,dc=example,dc=org", [][2][]string{{{"cn"}, {"admins"}}}),
			searchEntry(messageID, "cn=developers,ou=groups,dc=example,dc=org", [][2][]string{{{"cn"}, {"developers"}}}),
		)
	case search.present && has("objectClass") && search.scope == 0:
		if strings.Contains(search.base, "ou=groups") {
			if !f.groupMissing {
				entries = append(entries, searchEntry(messageID, testGroupDN, [][2][]string{
					{{"cn"}, {"admins"}},
					{{"gidNumber"}, {"1000"}},
					{{"member"}, {testUserDN, "uid=bob,ou=people,dc=example,dc=org"}},
				}))
			}
		} else if !f.userMissing {
			entries = append(entries, searchEntry(messageID, testUserDN, userAttributes()))
		}
	case search.present && has("uid"):
		if !f.findMissing {
			entries = append(entries,
				searchEntry(messageID, testUserDN, userAttributes()),
				searchEntry(messageID, "uid=bob,ou=people,dc=example,dc=org", [][2][]string{
					{{"uid"}, {"bob"}},
					{{"cn"}, {"Bob Example"}},
					{{"mail"}, {"bob@example.com"}},
				}),
			)
		}
	case has("groupOfNames"):
		entries = append(entries,
			searchEntry(messageID, testGroupDN, [][2][]string{
				{{"cn"}, {"admins"}},
				{{"gidNumber"}, {"1000"}},
				{{"member"}, {testUserDN}},
			}),
			searchEntry(messageID, "cn=developers,ou=groups,dc=example,dc=org", [][2][]string{
				{{"cn"}, {"developers"}},
				{{"gidNumber"}, {"1001"}},
			}),
		)
	case has("uid"):
		if !f.findMissing {
			entries = append(entries, searchEntry(messageID, testUserDN, userAttributes()))
		}
	}

	out := bytes.Buffer{}
	for _, entry := range entries {
		out.Write(entry)
	}
	out.Write(ldapResultMessage(messageID, 0x65, 0))
	return out.Bytes()
}

func userAttributes() [][2][]string {
	return [][2][]string{
		{{"uid"}, {"alice"}},
		{{"cn"}, {"Alice Example"}},
		{{"mail"}, {"alice@example.com"}},
		{{"memberOf"}, {"cn=admins,ou=groups,dc=example,dc=org"}},
		{{"description"}, nil},
	}
}

func bindPassword(raw []byte) string {
	for _, candidate := range []string{"service-secret", "wrong", "secret"} {
		if bytes.Contains(raw, []byte(candidate)) {
			return candidate
		}
	}
	return ""
}

func readLDAPMessage(r *bufio.Reader) ([]byte, []byte, error) {
	tag, err := r.ReadByte()
	if err != nil {
		return nil, nil, err
	}
	lengthByte, err := r.ReadByte()
	if err != nil {
		return nil, nil, err
	}
	raw := []byte{tag, lengthByte}
	length := int(lengthByte)
	if lengthByte&0x80 != 0 {
		count := int(lengthByte & 0x7f)
		if count == 0 || count > 4 {
			return nil, nil, io.ErrUnexpectedEOF
		}
		length = 0
		for i := 0; i < count; i++ {
			b, err := r.ReadByte()
			if err != nil {
				return nil, nil, err
			}
			raw = append(raw, b)
			length = length<<8 | int(b)
		}
	}
	body := make([]byte, length)
	if _, err := io.ReadFull(r, body); err != nil {
		return nil, nil, err
	}
	raw = append(raw, body...)
	return raw, body, nil
}

func berLength(length int) []byte {
	switch {
	case length < 0x80:
		return []byte{byte(length)}
	case length < 0x100:
		return []byte{0x81, byte(length)}
	default:
		return []byte{0x82, byte(length >> 8), byte(length)}
	}
}

func tlv(tag byte, content []byte) []byte {
	out := []byte{tag}
	out = append(out, berLength(len(content))...)
	return append(out, content...)
}

func berIntegerContent(value int) []byte {
	if value == 0 {
		return []byte{0}
	}
	var encoded []byte
	for value > 0 {
		encoded = append([]byte{byte(value & 0xff)}, encoded...)
		value >>= 8
	}
	if encoded[0]&0x80 != 0 {
		encoded = append([]byte{0}, encoded...)
	}
	return encoded
}

func ldapMessage(messageID int, op []byte) []byte {
	content := append(tlv(0x02, berIntegerContent(messageID)), op...)
	return tlv(0x30, content)
}

func ldapResultMessage(messageID int, opTag byte, code int) []byte {
	content := tlv(0x0a, berIntegerContent(code))
	content = append(content, tlv(0x04, nil)...)
	content = append(content, tlv(0x04, nil)...)
	return ldapMessage(messageID, tlv(opTag, content))
}

func searchEntry(messageID int, dn string, attributes [][2][]string) []byte {
	attributeList := bytes.Buffer{}
	for _, attribute := range attributes {
		values := bytes.Buffer{}
		for _, value := range attribute[1] {
			values.Write(tlv(0x04, []byte(value)))
		}
		entry := append(tlv(0x04, []byte(attribute[0][0])), tlv(0x31, values.Bytes())...)
		attributeList.Write(tlv(0x30, entry))
	}
	content := append(tlv(0x04, []byte(dn)), tlv(0x30, attributeList.Bytes())...)
	return ldapMessage(messageID, tlv(0x64, content))
}

func configureLDAP(t *testing.T, f *fakeLDAP) {
	t.Helper()
	prevURL, prevBase, prevBindDN, prevBindPW := _ldapURL, _ldapBaseDN, _ldapBindDN, _ldapBindPW
	prevUserAttr, prevGroupAttr := _ldapUserAttr, _ldapGroupAttr
	t.Cleanup(func() {
		_ldapURL, _ldapBaseDN, _ldapBindDN, _ldapBindPW = prevURL, prevBase, prevBindDN, prevBindPW
		_ldapUserAttr, _ldapGroupAttr = prevUserAttr, prevGroupAttr
	})
	_ldapURL = f.url()
	_ldapBaseDN = "dc=example,dc=org"
	_ldapBindDN = ""
	_ldapBindPW = ""
	_ldapUserAttr = "uid"
	_ldapGroupAttr = "memberOf"
}

func closedLDAPURL(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatalf("close listener: %v", err)
	}
	return "ldap://" + addr
}

func TestHandleHealthLDAP(t *testing.T) {
	t.Run("healthy without service bind", func(t *testing.T) {
		f := newFakeLDAP(t)
		configureLDAP(t, f)

		rec := httptest.NewRecorder()
		handleHealth(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d body=%q", rec.Code, rec.Body.String())
		}
		var body map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if body["status"] != "healthy" || body["base_dn"] != "dc=example,dc=org" {
			t.Fatalf("body = %v", body)
		}
	})

	t.Run("healthy with service bind", func(t *testing.T) {
		f := newFakeLDAP(t)
		configureLDAP(t, f)
		_ldapBindDN = "cn=service,dc=example,dc=org"
		_ldapBindPW = "service-secret"

		rec := httptest.NewRecorder()
		handleHealth(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d body=%q", rec.Code, rec.Body.String())
		}
		if got := f.snapshot().bindPasswords; len(got) != 1 || got[0] != "service-secret" {
			t.Fatalf("binds = %v", got)
		}
	})

	t.Run("service bind failure", func(t *testing.T) {
		f := newFakeLDAP(t)
		configureLDAP(t, f)
		_ldapBindDN = "cn=service,dc=example,dc=org"
		_ldapBindPW = "service-secret"
		f.set(func(f *fakeLDAP) { f.bindFail = true })

		rec := httptest.NewRecorder()
		handleHealth(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("status = %d", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "unhealthy") {
			t.Fatalf("body = %q", rec.Body.String())
		}
	})

	t.Run("dial failure", func(t *testing.T) {
		f := newFakeLDAP(t)
		configureLDAP(t, f)
		_ldapURL = closedLDAPURL(t)

		rec := httptest.NewRecorder()
		handleHealth(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("status = %d", rec.Code)
		}
	})
}

func TestHandleAuthLDAP(t *testing.T) {
	t.Run("method not allowed", func(t *testing.T) {
		f := newFakeLDAP(t)
		configureLDAP(t, f)
		rec := httptest.NewRecorder()
		handleAuth(rec, httptest.NewRequest(http.MethodGet, "/auth", nil))
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("status = %d", rec.Code)
		}
	})

	t.Run("invalid JSON", func(t *testing.T) {
		f := newFakeLDAP(t)
		configureLDAP(t, f)
		rec := httptest.NewRecorder()
		handleAuth(rec, httptest.NewRequest(http.MethodPost, "/auth", strings.NewReader("{")))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d", rec.Code)
		}
	})

	t.Run("dial failure", func(t *testing.T) {
		f := newFakeLDAP(t)
		configureLDAP(t, f)
		_ldapURL = closedLDAPURL(t)
		rec := httptest.NewRecorder()
		handleAuth(rec, httptest.NewRequest(http.MethodPost, "/auth", strings.NewReader(`{"username":"alice","password":"secret"}`)))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d", rec.Code)
		}
	})

	t.Run("user not found", func(t *testing.T) {
		f := newFakeLDAP(t)
		configureLDAP(t, f)
		f.set(func(f *fakeLDAP) { f.findMissing = true })
		rec := httptest.NewRecorder()
		handleAuth(rec, httptest.NewRequest(http.MethodPost, "/auth", strings.NewReader(`{"username":"alice","password":"secret"}`)))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d body=%q", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "User not found") {
			t.Fatalf("body = %q", rec.Body.String())
		}
	})

	t.Run("invalid credentials", func(t *testing.T) {
		f := newFakeLDAP(t)
		configureLDAP(t, f)
		rec := httptest.NewRecorder()
		handleAuth(rec, httptest.NewRequest(http.MethodPost, "/auth", strings.NewReader(`{"username":"alice","password":"wrong"}`)))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "Invalid credentials") {
			t.Fatalf("body = %q", rec.Body.String())
		}
	})

	t.Run("user lookup failure after bind", func(t *testing.T) {
		f := newFakeLDAP(t)
		configureLDAP(t, f)
		f.set(func(f *fakeLDAP) { f.userMissing = true })
		rec := httptest.NewRecorder()
		handleAuth(rec, httptest.NewRequest(http.MethodPost, "/auth", strings.NewReader(`{"username":"alice","password":"secret"}`)))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d body=%q", rec.Code, rec.Body.String())
		}
	})

	t.Run("success returns user and groups", func(t *testing.T) {
		f := newFakeLDAP(t)
		configureLDAP(t, f)
		rec := httptest.NewRecorder()
		handleAuth(rec, httptest.NewRequest(http.MethodPost, "/auth", strings.NewReader(`{"username":"alice","password":"secret"}`)))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d body=%q", rec.Code, rec.Body.String())
		}
		var body AuthResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if !body.Success || body.User == nil {
			t.Fatalf("body = %+v", body)
		}
		if body.User.UID != "alice" || body.User.CN != "Alice Example" || body.User.Email != "alice@example.com" {
			t.Fatalf("user = %+v", body.User)
		}
		if len(body.User.Groups) != 2 || body.User.Groups[0] != "admins" || body.User.Groups[1] != "developers" {
			t.Fatalf("groups = %v", body.User.Groups)
		}
		if body.User.Attributes["mail"] != "alice@example.com" {
			t.Fatalf("attributes = %v", body.User.Attributes)
		}
	})
}

func TestHandleUserLDAP(t *testing.T) {
	escapedUser := url.PathEscape(testUserDN)

	t.Run("missing DN", func(t *testing.T) {
		f := newFakeLDAP(t)
		configureLDAP(t, f)
		rec := httptest.NewRecorder()
		handleUser(rec, httptest.NewRequest(http.MethodGet, "/user/", nil))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d", rec.Code)
		}
	})

	t.Run("dial failure", func(t *testing.T) {
		f := newFakeLDAP(t)
		configureLDAP(t, f)
		_ldapURL = closedLDAPURL(t)
		rec := httptest.NewRecorder()
		handleUser(rec, httptest.NewRequest(http.MethodGet, "/user/"+escapedUser, nil))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d", rec.Code)
		}
	})

	t.Run("get success", func(t *testing.T) {
		f := newFakeLDAP(t)
		configureLDAP(t, f)
		rec := httptest.NewRecorder()
		handleUser(rec, httptest.NewRequest(http.MethodGet, "/user/"+escapedUser, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d body=%q", rec.Code, rec.Body.String())
		}
		var user User
		if err := json.Unmarshal(rec.Body.Bytes(), &user); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if user.DN != testUserDN || user.UID != "alice" || len(user.Groups) != 2 {
			t.Fatalf("user = %+v", user)
		}
	})

	t.Run("get not found", func(t *testing.T) {
		f := newFakeLDAP(t)
		configureLDAP(t, f)
		f.set(func(f *fakeLDAP) { f.userMissing = true })
		rec := httptest.NewRecorder()
		handleUser(rec, httptest.NewRequest(http.MethodGet, "/user/"+escapedUser, nil))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d body=%q", rec.Code, rec.Body.String())
		}
	})

	t.Run("delete success", func(t *testing.T) {
		f := newFakeLDAP(t)
		configureLDAP(t, f)
		rec := httptest.NewRecorder()
		handleUser(rec, httptest.NewRequest(http.MethodDelete, "/user/"+escapedUser, nil))
		if rec.Code != http.StatusNoContent {
			t.Fatalf("status = %d body=%q", rec.Code, rec.Body.String())
		}
		if got := f.snapshot().deleteCount; got != 1 {
			t.Fatalf("delete count = %d", got)
		}
	})

	t.Run("delete failure", func(t *testing.T) {
		f := newFakeLDAP(t)
		configureLDAP(t, f)
		f.set(func(f *fakeLDAP) { f.deleteFail = true })
		rec := httptest.NewRecorder()
		handleUser(rec, httptest.NewRequest(http.MethodDelete, "/user/"+escapedUser, nil))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d", rec.Code)
		}
	})
}

func TestHandleUsersLDAP(t *testing.T) {
	t.Run("dial failure", func(t *testing.T) {
		f := newFakeLDAP(t)
		configureLDAP(t, f)
		_ldapURL = closedLDAPURL(t)
		rec := httptest.NewRecorder()
		handleUsers(rec, httptest.NewRequest(http.MethodGet, "/users", nil))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d", rec.Code)
		}
	})

	t.Run("search failure", func(t *testing.T) {
		f := newFakeLDAP(t)
		configureLDAP(t, f)
		f.set(func(f *fakeLDAP) { f.searchFail = true })
		rec := httptest.NewRecorder()
		handleUsers(rec, httptest.NewRequest(http.MethodGet, "/users", nil))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d", rec.Code)
		}
	})

	t.Run("success", func(t *testing.T) {
		f := newFakeLDAP(t)
		configureLDAP(t, f)
		rec := httptest.NewRecorder()
		handleUsers(rec, httptest.NewRequest(http.MethodGet, "/users", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d body=%q", rec.Code, rec.Body.String())
		}
		var body struct {
			Items []User `json:"items"`
			Total int    `json:"total"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if body.Total != 2 || len(body.Items) != 2 {
			t.Fatalf("body = %+v", body)
		}
		if body.Items[0].UID != "alice" || body.Items[1].UID != "bob" {
			t.Fatalf("items = %+v", body.Items)
		}
	})
}

func TestHandleGroupsLDAP(t *testing.T) {
	t.Run("dial failure", func(t *testing.T) {
		f := newFakeLDAP(t)
		configureLDAP(t, f)
		_ldapURL = closedLDAPURL(t)
		rec := httptest.NewRecorder()
		handleGroups(rec, httptest.NewRequest(http.MethodGet, "/groups", nil))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d", rec.Code)
		}
	})

	t.Run("search failure", func(t *testing.T) {
		f := newFakeLDAP(t)
		configureLDAP(t, f)
		f.set(func(f *fakeLDAP) { f.searchFail = true })
		rec := httptest.NewRecorder()
		handleGroups(rec, httptest.NewRequest(http.MethodGet, "/groups", nil))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d", rec.Code)
		}
	})

	t.Run("success", func(t *testing.T) {
		f := newFakeLDAP(t)
		configureLDAP(t, f)
		rec := httptest.NewRecorder()
		handleGroups(rec, httptest.NewRequest(http.MethodGet, "/groups", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d body=%q", rec.Code, rec.Body.String())
		}
		var body struct {
			Items []Group `json:"items"`
			Total int     `json:"total"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if body.Total != 2 || len(body.Items) != 2 {
			t.Fatalf("body = %+v", body)
		}
		if body.Items[0].GID != "1000" || len(body.Items[0].Members) != 1 {
			t.Fatalf("group = %+v", body.Items[0])
		}
	})
}

func TestHandleGroupLDAP(t *testing.T) {
	escapedGroup := url.PathEscape(testGroupDN)

	t.Run("missing DN", func(t *testing.T) {
		f := newFakeLDAP(t)
		configureLDAP(t, f)
		rec := httptest.NewRecorder()
		handleGroup(rec, httptest.NewRequest(http.MethodGet, "/group/", nil))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d", rec.Code)
		}
	})

	t.Run("dial failure", func(t *testing.T) {
		f := newFakeLDAP(t)
		configureLDAP(t, f)
		_ldapURL = closedLDAPURL(t)
		rec := httptest.NewRecorder()
		handleGroup(rec, httptest.NewRequest(http.MethodGet, "/group/"+escapedGroup, nil))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d", rec.Code)
		}
	})

	t.Run("not found", func(t *testing.T) {
		f := newFakeLDAP(t)
		configureLDAP(t, f)
		f.set(func(f *fakeLDAP) { f.groupMissing = true })
		rec := httptest.NewRecorder()
		handleGroup(rec, httptest.NewRequest(http.MethodGet, "/group/"+escapedGroup, nil))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d body=%q", rec.Code, rec.Body.String())
		}
	})

	t.Run("success", func(t *testing.T) {
		f := newFakeLDAP(t)
		configureLDAP(t, f)
		rec := httptest.NewRecorder()
		handleGroup(rec, httptest.NewRequest(http.MethodGet, "/group/"+escapedGroup, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d body=%q", rec.Code, rec.Body.String())
		}
		var group Group
		if err := json.Unmarshal(rec.Body.Bytes(), &group); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if group.CN != "admins" || group.GID != "1000" || len(group.Members) != 2 {
			t.Fatalf("group = %+v", group)
		}
	})
}

func TestGetEnvOrLDAP(t *testing.T) {
	t.Setenv("ORION_TEST_LDAP_ENV", "")
	if got := getEnvOr("ORION_TEST_LDAP_ENV", "fallback"); got != "fallback" {
		t.Fatalf("got %q", got)
	}
	t.Setenv("ORION_TEST_LDAP_ENV", "value")
	if got := getEnvOr("ORION_TEST_LDAP_ENV", "fallback"); got != "value" {
		t.Fatalf("got %q", got)
	}
}
