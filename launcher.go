// QuizRank student-only localhost launcher.
package main

import (
 "bytes"
 "crypto/rand"
 "crypto/subtle"
 "encoding/hex"
 "encoding/json"
 "fmt"
 "io"
 "log"
 "net"
 "net/http"
 "os"
 "os/exec"
 "path/filepath"
 "runtime"
 "strings"
 "time"
)

const host = "127.0.0.1:17384"
const origin = "http://" + host
const model = "qwen3:0.6b"
var busy = make(chan struct{}, 1)
var client = &http.Client{Transport: &http.Transport{Proxy:nil}, Timeout:180*time.Second, CheckRedirect:func(r *http.Request, via []*http.Request) error {return http.ErrUseLastResponse}}
func response(w http.ResponseWriter, status int, v any) {w.Header().Set("Content-Type","application/json; charset=utf-8");w.WriteHeader(status); _=json.NewEncoder(w).Encode(v)}
func fail(w http.ResponseWriter,status int,s string){response(w,status,map[string]string{"error":s})}
func ollama(path string, payload any, dest any) error {
 var body io.Reader; method:="GET"
 if payload!=nil {b,e:=json.Marshal(payload);if e!=nil{return e};body=bytes.NewReader(b);method="POST"}
 req,e:=http.NewRequest(method,"http://127.0.0.1:11434"+path,body);if e!=nil{return e};req.Header.Set("Content-Type","application/json")
 res,e:=client.Do(req);if e!=nil{return e};defer res.Body.Close();if res.StatusCode!=200{return fmt.Errorf("Ollama status %d",res.StatusCode)}
 return json.NewDecoder(io.LimitReader(res.Body,2000000)).Decode(dest)
}
func installed() bool {
 var tags struct{Models []struct{Name string `json:"name"`;RemoteModel string `json:"remote_model"`;RemoteHost string `json:"remote_host"`} `json:"models"`}
 if ollama("/api/tags",nil,&tags)!=nil{return false};for _,m:=range tags.Models{if m.Name==model&&m.RemoteModel==""&&m.RemoteHost==""{return true}};return false
}
func limit(s string,n int) string {r:=[]rune(s);if len(r)>n{return string(r[:n])};return s}
func handler(page, cloud []byte,token string) http.HandlerFunc {return func(w http.ResponseWriter,r *http.Request){
 w.Header().Set("Cache-Control","no-store");w.Header().Set("X-Content-Type-Options","nosniff");w.Header().Set("Referrer-Policy","no-referrer");w.Header().Set("X-Frame-Options","SAMEORIGIN")
 if r.Host!=host{fail(w,403,"Invalid host.");return}
 if r.Method=="GET"&&(r.URL.Path=="/"||r.URL.Path=="/index.html"){w.Header().Set("Content-Type","text/html; charset=utf-8");_,_=w.Write(page);return}
 if r.Method=="GET"&&r.URL.Path=="/quizrank-cloud.js"&&cloud!=nil{w.Header().Set("Content-Type","text/javascript; charset=utf-8");_,_=w.Write(cloud);return}
 if r.Method!="POST"||r.URL.Path!="/api/zen"{fail(w,404,"Not found.");return}
 if r.Header.Get("Origin")!=origin||subtle.ConstantTimeCompare([]byte(r.Header.Get("X-QuizRank-Token")),[]byte(token))!=1{fail(w,403,"Local request authorization failed.");return}
 if !strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")),"application/json"){fail(w,400,"JSON required.");return}
 var d struct{Message string `json:"message"`;Context *struct{Prompt string `json:"prompt"`;Options any `json:"options"`;Submitted bool `json:"submitted"`;Explanation string `json:"explanation"`} `json:"context"`}
 decoder:=json.NewDecoder(http.MaxBytesReader(w,r.Body,16384));if decoder.Decode(&d)!=nil||strings.TrimSpace(d.Message)==""||len([]rune(d.Message))>1200{fail(w,400,"Enter a question of up to 1200 characters.");return};if decoder.Decode(new(any))!=io.EOF{fail(w,400,"Invalid JSON request.");return}
 select{case busy<-struct{}{}:defer func(){<-busy}();default:fail(w,429,"Zen is busy. Try again shortly.");return}
 if !installed(){fail(w,503,"Open Ollama and install "+model+", then retry.");return}
 message:=d.Message;if c:=d.Context;c!=nil{message+="\nPractice question: "+limit(c.Prompt,2000)+"\nOptions: "+limit(fmt.Sprint(c.Options),1000);if c.Submitted{message+="\nExplanation: "+limit(c.Explanation,2000)}else{message+="\nGive a conceptual hint without revealing the answer."}}
 system:="You are Zen, a computer science study tutor. Explain clearly, acknowledge uncertainty, keep responses age appropriate, and give hints for unfinished practice. Do not claim to evaluate official exams."
 payload:=map[string]any{"model":model,"messages":[]map[string]string{{"role":"system","content":system},{"role":"user","content":message}},"stream":false,"think":false,"options":map[string]int{"num_predict":512,"num_ctx":2048}}
 var out struct{Message struct{Content string `json:"content"`} `json:"message"`};if ollama("/api/chat",payload,&out)!=nil{fail(w,503,"Zen is unavailable or timed out. Check Ollama and the installed model.");return};if strings.TrimSpace(out.Message.Content)==""{fail(w,502,"Zen returned no answer. Try a shorter question.");return};response(w,200,map[string]string{"reply":strings.TrimSpace(out.Message.Content)})
}}
func openBrowser(){var cmd *exec.Cmd;switch runtime.GOOS{case "windows":cmd=exec.Command("rundll32.exe","url.dll,FileProtocolHandler",origin+"/");case "darwin":cmd=exec.Command("open",origin+"/");default:cmd=exec.Command("xdg-open",origin+"/")};if e:=cmd.Start();e!=nil{log.Println("Open the URL manually:",origin)}}
func main(){
 exe,e:=os.Executable();if e!=nil{log.Fatal(e)};p,e:=os.ReadFile(filepath.Join(filepath.Dir(exe),"index.html"));if e!=nil{log.Fatal("Extract the entire ZIP first: ",e)}
 cloud,e:=os.ReadFile(filepath.Join(filepath.Dir(exe),"quizrank-cloud.js"));if e!=nil&&!os.IsNotExist(e){log.Fatal("Cannot read account client: ",e)}
 b:=make([]byte,32);if _,e=rand.Read(b);e!=nil{log.Fatal(e)};token:=hex.EncodeToString(b);page:=bytes.ReplaceAll(p,[]byte("__QR_LOCAL_TOKEN__"),[]byte(token))
 listener,e:=net.Listen("tcp",host);if e!=nil{log.Fatal("Cannot start QuizRank: ",e)};defer listener.Close()
 log.Println("QuizRank:",origin+"/");log.Println("Keep this window open. Ctrl+C stops the server. Ollama must be running for Zen.")
 if os.Getenv("QUIZRANK_NO_BROWSER")!="1"{go openBrowser()}
 server:=&http.Server{Handler:handler(page,cloud,token),ReadHeaderTimeout:5*time.Second,ReadTimeout:15*time.Second,WriteTimeout:380*time.Second,IdleTimeout:30*time.Second,MaxHeaderBytes:16384};log.Fatal(server.Serve(listener))
}
