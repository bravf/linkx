// EasyTier v2.7.2 native ABI v3. Resolve the complete interface before use.
// Loaded once per process. Rust owns a process-global runtime and background threads.
#include <stdbool.h>
#include <stdint.h>
#include <stdlib.h>
#ifdef _WIN32
#include <windows.h>
#define SYM(n) GetProcAddress(lib, #n)
#else
#include <dlfcn.h>
#define SYM(n) dlsym(lib, #n)
#endif
typedef uint64_t U;
typedef uint32_t N;
typedef struct {uint16_t family,port; uint8_t address[16];} Addr;
typedef struct {U id; uint16_t kind,status;} Done;
_Static_assert(sizeof(Addr)==20 && sizeof(Done)==16,"unsupported platform");
#define API(X) \
 X(linkx_peer_count,const char*) \
 X(linkx_seed_port,const char*) \
 X(linkx_upstream_policy_v2,void) \
 X(linkx_stream_only_v3,void) \
 X(run_network_instance,const char*) \
 X(delete_network_instance,const char**,size_t) \
 X(data_plane_session_open,const char*,U*) \
 X(data_plane_session_close,U) \
 X(data_plane_completion_wait,U,U) \
 X(data_plane_completion_drain,U,Done*,N) \
 X(data_plane_operation_free,U,U) \
 X(data_plane_resource_close,U,U) \
 X(data_plane_resource_deadline_set,U,U,N,U) \
 X(data_plane_udp_bind_submit,U,uint16_t,U,U*) \
 X(data_plane_udp_send_submit,U,U,Addr,const uint8_t*,N,U*) \
 X(data_plane_udp_receive_submit,U,U,N,U*) \
 X(data_plane_udp_bind_result_take,U,U,U*,Addr*) \
 X(data_plane_udp_send_result_take,U,U,N*) \
 X(data_plane_udp_receive_result_take,U,U,uint8_t*,N,N*,Addr*,bool*) \
 X(data_plane_tcp_connect_submit,U,Addr,U,U*) \
 X(data_plane_tcp_bind_submit,U,uint16_t,U,U*) \
 X(data_plane_tcp_accept_submit,U,U,U,U*) \
 X(data_plane_tcp_read_submit,U,U,N,U*) \
 X(data_plane_tcp_write_submit,U,U,const uint8_t*,N,U*) \
 X(data_plane_tcp_connect_result_take,U,U,U*,Addr*,Addr*) \
 X(data_plane_tcp_bind_result_take,U,U,U*,Addr*) \
 X(data_plane_tcp_accept_result_take,U,U,U*,Addr*,Addr*) \
 X(data_plane_tcp_read_result_take,U,U,uint8_t*,N,N*,bool*) \
 X(data_plane_tcp_write_result_take,U,U,N*)
#define DECLARE(name,...) static int (*f_##name)(__VA_ARGS__);
API(DECLARE)
typedef struct {const char *key, *value;} LXInfo;
static int (*lx_events_fn)(const char*,U*,size_t);
static int lx_events(const char *name,U *values) {
    return lx_events_fn ? lx_events_fn(name,values,33) : -1;
}
static int (*lx_startup_fn)(const char*,U*,size_t);
static int lx_startup(const char *name,U *values) {
    return lx_startup_fn ? lx_startup_fn(name,values,7) : -1;
}
static int (*lx_collect)(LXInfo*,size_t);
static void (*lx_free_string)(const char*);
static int lx_load(const char *path) {
#ifdef _WIN32
    WCHAR w[32768];
    if(!MultiByteToWideChar(CP_UTF8,MB_ERR_INVALID_CHARS,path,-1,w,32768))return 0;
    HMODULE lib=LoadLibraryExW(w,NULL,LOAD_LIBRARY_SEARCH_DLL_LOAD_DIR|LOAD_LIBRARY_SEARCH_SYSTEM32);
#else
    void *lib=dlopen(path,RTLD_LOCAL|RTLD_NOW);
#endif
    if(!lib)return 0;
#define LOAD(name,...) f_##name=(__typeof__(f_##name))SYM(name);if(!f_##name)return 0;
    API(LOAD)
    lx_events_fn=(__typeof__(lx_events_fn))SYM(linkx_events_v1);
    lx_startup_fn=(__typeof__(lx_startup_fn))SYM(linkx_startup_v1);
    // Optional telemetry must never disable the transport.
    lx_collect=(__typeof__(lx_collect))SYM(collect_network_infos);
    lx_free_string=(__typeof__(lx_free_string))SYM(free_string);
    return f_linkx_stream_only_v3()==3 && f_linkx_upstream_policy_v2()==2;
}
static int lx_infos(LXInfo *out, size_t n) {
    return lx_collect && lx_free_string ? lx_collect(out,n) : -1;
}
static void lx_release_infos(LXInfo *out, size_t n) {
    if(!lx_free_string) return;
    for(size_t i=0; i<n; ++i) {
        if(out[i].key) lx_free_string(out[i].key);
        if(out[i].value) lx_free_string(out[i].value);
    }
}
static int lx_peer_count(const char *name){return f_linkx_peer_count(name);}
static int lx_seed_port(const char *name){return f_linkx_seed_port(name);}
static int lx_start(const char *toml){return f_run_network_instance(toml);}
static int lx_open(const char *name,U *s){return f_data_plane_session_open(name,s);}
static int lx_delete(const char *name){return f_delete_network_instance(&name,1);}
static int lx_stop(U s){return f_data_plane_session_close(s);}
static int lx_close(U s,U r){return f_data_plane_resource_close(s,r);}
static int lx_deadline(U s,U r,N dir,U ms){return f_data_plane_resource_deadline_set(s,r,dir,ms);}
static void lx_free(U s,U op){f_data_plane_operation_free(s,op);}
static int lx_wait(U s,Done *d,N n){
    int rc=f_data_plane_completion_wait(s,UINT64_MAX);
    if(rc<=0)return -1;
    return f_data_plane_completion_drain(s,d,n);
}
static int lx_submit(U s,int kind,U r,Addr peer,uint8_t *buf,N n,U *op){
    switch(kind){
    case 6:return f_data_plane_udp_bind_submit(s,peer.port,2000,op);
    case 7:return f_data_plane_udp_send_submit(s,r,peer,buf,n,op);
    case 8:return f_data_plane_udp_receive_submit(s,r,n,op);
    case 1:return f_data_plane_tcp_connect_submit(s,peer,3000,op);
    case 2:return f_data_plane_tcp_bind_submit(s,peer.port,3000,op);
    case 3:return f_data_plane_tcp_accept_submit(s,r,5000,op);
    case 4:return f_data_plane_tcp_read_submit(s,r,n,op);
    case 5:return f_data_plane_tcp_write_submit(s,r,buf,n,op);
    default:return -12;
    }
}
static int lx_take(U s,int kind,U op,uint8_t *buf,N n,U *out,Addr *addr){
    Addr local={0},peer={0};
    N len=0;
    bool eof=false;
    int rc;
    switch(kind){
    case 6:return f_data_plane_udp_bind_result_take(s,op,out,addr);
    case 7:rc=f_data_plane_udp_send_result_take(s,op,&len);break;
    case 8:rc=f_data_plane_udp_receive_result_take(s,op,buf,n,&len,addr,&eof);
           if(eof) return -12;
           break;
    case 1:return f_data_plane_tcp_connect_result_take(s,op,out,&local,&peer);
    case 2:return f_data_plane_tcp_bind_result_take(s,op,out,&local);
    case 3:return f_data_plane_tcp_accept_result_take(s,op,out,&local,&peer);
    case 4:rc=f_data_plane_tcp_read_result_take(s,op,buf,n,&len,&eof);break;
    case 5:rc=f_data_plane_tcp_write_result_take(s,op,&len);break;
    default:return -12;
    }
    *out=len;
    return rc;
}
