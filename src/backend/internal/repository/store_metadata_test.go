package repository

import (
    "fmt"
    "net/http"
    "net/http/httptest"
    "strings"
    "testing"
)

func TestRC1042StoreMetadataOptionalAndBounded(t *testing.T) {
    good := Entry{IconURL:"https://cdn.example.com/icon.png",Screenshots:[]string{"https://cdn.example.com/a.webp"}, Categories:[]string{"Productivity","Tools"},ReleaseNotes:"Fixed startup\nImproved search"}
    if err:=validateStoreMetadata(good);err!=nil {t.Fatal(err)}
    if err:=validateStoreMetadata(Entry{});err!=nil {t.Fatalf("legacy entries broken: %v",err)}
    invalid:=[]Entry{
       {IconURL:"javascript:alert(1)"}, {IconURL:"http://example.org/icon.svg"},
       {Screenshots:[]string{"file:///etc/passwd"}},
       {Screenshots:make([]string,9)},
       {Categories:[]string{"Tools","tools"}}, {Categories:[]string{""}},
       {Categories:[]string{strings.Repeat("x",33)}},
       {ReleaseNotes:strings.Repeat("a",4001)},
    }
    for i, entry:=range invalid {if err:=validateStoreMetadata(entry);err==nil {t.Fatalf("invalid metadata case %d accepted",i)}}
}

func TestRC1042RepositoryMetadataRefreshPersistence(t *testing.T) {
    content:=`{"schema":"nelvi.repository/v1","entries":[{"id":"example.notes","name":"Notes","kind":"app","version":"1.2.0","artifactUrl":"https://example.com/notes.napp","iconUrl":"https://example.com/icon.png","screenshots":["https://example.com/1.png"],"categories":["Office"],"releaseNotes":"New editor"}]}`
    ts:=httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){fmt.Fprint(w,content)}));defer ts.Close()
    svc,err:=New(t.TempDir());if err!=nil{t.Fatal(err)};svc.client=ts.Client()
    source,err:=svc.Add("Sample",ts.URL);if err!=nil{t.Fatal(err)}
    if _,err=svc.Refresh(source.ID);err!=nil{t.Fatal(err)}
    entries:=svc.Catalog();if len(entries)!=1||entries[0].IconURL==""||len(entries[0].Screenshots)!=1||entries[0].ReleaseNotes!="New editor"{t.Fatalf("metadata missing: %+v",entries)}
    content=strings.Replace(content,`"iconUrl":"https://example.com/icon.png"`,`"iconUrl":"javascript:alert(1)"`,1)
    if _,err=svc.Refresh(source.ID);err==nil{t.Fatal("unsafe media accepted")}
    entries=svc.Catalog();if len(entries)!=1||entries[0].IconURL!="https://example.com/icon.png"{t.Fatalf("failed refresh discarded known-good metadata: %+v",entries)}
    reloaded,err:=New(strings.TrimSuffix(svc.path,"/repositories.json"));if err!=nil{t.Fatal(err)}
    if len(reloaded.Catalog())!=1||reloaded.Catalog()[0].IconURL==""{t.Fatal("metadata not persisted")}
}
