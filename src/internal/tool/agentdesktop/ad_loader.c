// ad_loader.c —— agent-desktop FFI 的运行时动态加载器（Windows）。
//
// 通过 LoadLibraryW + GetProcAddress 解析 agent_desktop_ffi.dll 的符号，
// 不在链接期产生对 DLL 的硬依赖，因此即使 DLL 缺失，宿主也能编译、启动，
// 只是 cad_loaded() 返回 0、Go 侧 IsAvailable() 为 false。
//
// 整文件仅在 Windows 下参与编译；非 Windows 平台（如跨平台 go build ./...）
// 该文件为空翻译单元，不提供也不引用任何 cad_* 符号（此时由 loader_other.go
// 的纯 Go 桩提供 ffi* 实现）。
#ifdef _WIN32

#include "ad_loader.h"

static HMODULE g_h = NULL;
static int g_loaded = 0;

typedef uint32_t (*PFN_abi_version)(void);
typedef AdResult (*PFN_init)(uint32_t);
typedef struct AdAdapter* (*PFN_adapter_create)(void);
typedef struct AdAdapter* (*PFN_adapter_create_session)(const char*);
typedef void (*PFN_adapter_destroy)(struct AdAdapter*);
typedef AdResult (*PFN_snapshot)(const struct AdAdapter*, const char*, int32_t, uint8_t, bool, bool, char**);
typedef AdResult (*PFN_execute_by_ref)(const struct AdAdapter*, const char*, const struct AdAction*, int32_t, char**);
typedef AdResult (*PFN_status)(const struct AdAdapter*, char**);
typedef AdResult (*PFN_version)(char**);
typedef AdResult (*PFN_get_clipboard)(const struct AdAdapter*, char**);
typedef AdResult (*PFN_set_clipboard)(const struct AdAdapter*, const char*);
typedef AdResult (*PFN_clear_clipboard)(const struct AdAdapter*);
typedef AdResult (*PFN_list_apps)(const struct AdAdapter*, struct AdAppList**);
typedef uint32_t (*PFN_app_list_count)(const struct AdAppList*);
typedef const struct AdAppInfo* (*PFN_app_list_get)(const struct AdAppList*, uint32_t);
typedef void (*PFN_app_list_free)(struct AdAppList*);
typedef AdResult (*PFN_launch_app_exact)(const struct AdAdapter*, const char*, uint64_t, struct AdExactWindowInfo*);
typedef AdResult (*PFN_close_app)(const struct AdAdapter*, const char*, bool);
typedef AdResult (*PFN_list_displays)(const struct AdAdapter*, struct AdDisplayList**);
typedef uint32_t (*PFN_display_list_count)(const struct AdDisplayList*);
typedef const struct AdDisplayInfo* (*PFN_display_list_get)(const struct AdDisplayList*, uint32_t);
typedef void (*PFN_display_list_free)(struct AdDisplayList*);
typedef AdResult (*PFN_wait)(const struct AdAdapter*, const struct AdWaitArgs*, char**);
typedef AdResult (*PFN_screenshot)(const struct AdAdapter*, const struct AdScreenshotTarget*, struct AdImageBuffer**);
typedef const uint8_t* (*PFN_img_data)(const struct AdImageBuffer*);
typedef uint64_t (*PFN_img_size)(const struct AdImageBuffer*);
typedef uint32_t (*PFN_img_width)(const struct AdImageBuffer*);
typedef uint32_t (*PFN_img_height)(const struct AdImageBuffer*);
typedef void (*PFN_img_free)(struct AdImageBuffer*);
typedef AdResult (*PFN_free_string)(char*);
typedef const char* (*PFN_last_error_message)(void);
typedef const char* (*PFN_last_error_suggestion)(void);
typedef AdResult (*PFN_list_notifications)(const struct AdAdapter*, const struct AdNotificationFilter*, struct AdNotificationList**);
typedef uint32_t (*PFN_notif_list_count)(const struct AdNotificationList*);
typedef const struct AdNotificationInfo* (*PFN_notif_list_get)(const struct AdNotificationList*, uint32_t);
typedef void (*PFN_notif_list_free)(struct AdNotificationList*);
typedef AdResult (*PFN_dismiss_notification)(const struct AdAdapter*, uint32_t, const char*, const char*, const char*);
typedef AdResult (*PFN_dismiss_all_notifications)(const struct AdAdapter*, const char*, struct AdNotificationList**, struct AdNotificationList**);
typedef void (*PFN_dismiss_all_free)(struct AdNotificationList*, struct AdNotificationList*);

static PFN_abi_version fp_abi_version;
static PFN_init fp_init;
static PFN_adapter_create fp_adapter_create;
static PFN_adapter_create_session fp_adapter_create_session;
static PFN_adapter_destroy fp_adapter_destroy;
static PFN_snapshot fp_snapshot;
static PFN_execute_by_ref fp_execute_by_ref;
static PFN_status fp_status;
static PFN_version fp_version;
static PFN_get_clipboard fp_get_clipboard;
static PFN_set_clipboard fp_set_clipboard;
static PFN_clear_clipboard fp_clear_clipboard;
static PFN_list_apps fp_list_apps;
static PFN_app_list_count fp_app_list_count;
static PFN_app_list_get fp_app_list_get;
static PFN_app_list_free fp_app_list_free;
static PFN_launch_app_exact fp_launch_app_exact;
static PFN_close_app fp_close_app;
static PFN_list_displays fp_list_displays;
static PFN_display_list_count fp_display_list_count;
static PFN_display_list_get fp_display_list_get;
static PFN_display_list_free fp_display_list_free;
static PFN_wait fp_wait;
static PFN_screenshot fp_screenshot;
static PFN_img_data fp_img_data;
static PFN_img_size fp_img_size;
static PFN_img_width fp_img_width;
static PFN_img_height fp_img_height;
static PFN_img_free fp_img_free;
static PFN_free_string fp_free_string;
static PFN_last_error_message fp_last_error_message;
static PFN_last_error_suggestion fp_last_error_suggestion;
static PFN_list_notifications fp_list_notifications;
static PFN_notif_list_count fp_notif_list_count;
static PFN_notif_list_get fp_notif_list_get;
static PFN_notif_list_free fp_notif_list_free;
static PFN_dismiss_notification fp_dismiss_notification;
static PFN_dismiss_all_notifications fp_dismiss_all_notifications;
static PFN_dismiss_all_free fp_dismiss_all_free;

static void* cad_resolve(const char* name){ return (void*)GetProcAddress(g_h, name); }

static int cad_do_load(void){
  if (g_loaded) return g_h != NULL;
  g_h = LoadLibraryW(L"agent_desktop_ffi.dll");
  if (!g_h) { g_loaded = 1; return 0; }
  fp_abi_version = (PFN_abi_version)cad_resolve("ad_abi_version");
  fp_init = (PFN_init)cad_resolve("ad_init");
  fp_adapter_create = (PFN_adapter_create)cad_resolve("ad_adapter_create");
  fp_adapter_create_session = (PFN_adapter_create_session)cad_resolve("ad_adapter_create_with_session");
  fp_adapter_destroy = (PFN_adapter_destroy)cad_resolve("ad_adapter_destroy");
  fp_snapshot = (PFN_snapshot)cad_resolve("ad_snapshot");
  fp_execute_by_ref = (PFN_execute_by_ref)cad_resolve("ad_execute_by_ref");
  fp_status = (PFN_status)cad_resolve("ad_status");
  fp_version = (PFN_version)cad_resolve("ad_version");
  fp_get_clipboard = (PFN_get_clipboard)cad_resolve("ad_get_clipboard");
  fp_set_clipboard = (PFN_set_clipboard)cad_resolve("ad_set_clipboard");
  fp_clear_clipboard = (PFN_clear_clipboard)cad_resolve("ad_clear_clipboard");
  fp_list_apps = (PFN_list_apps)cad_resolve("ad_list_apps");
  fp_app_list_count = (PFN_app_list_count)cad_resolve("ad_app_list_count");
  fp_app_list_get = (PFN_app_list_get)cad_resolve("ad_app_list_get");
  fp_app_list_free = (PFN_app_list_free)cad_resolve("ad_app_list_free");
  fp_launch_app_exact = (PFN_launch_app_exact)cad_resolve("ad_launch_app_exact");
  fp_close_app = (PFN_close_app)cad_resolve("ad_close_app");
  fp_list_displays = (PFN_list_displays)cad_resolve("ad_list_displays");
  fp_display_list_count = (PFN_display_list_count)cad_resolve("ad_display_list_count");
  fp_display_list_get = (PFN_display_list_get)cad_resolve("ad_display_list_get");
  fp_display_list_free = (PFN_display_list_free)cad_resolve("ad_display_list_free");
  fp_wait = (PFN_wait)cad_resolve("ad_wait");
  fp_screenshot = (PFN_screenshot)cad_resolve("ad_screenshot");
  fp_img_data = (PFN_img_data)cad_resolve("ad_image_buffer_data");
  fp_img_size = (PFN_img_size)cad_resolve("ad_image_buffer_size");
  fp_img_width = (PFN_img_width)cad_resolve("ad_image_buffer_width");
  fp_img_height = (PFN_img_height)cad_resolve("ad_image_buffer_height");
  fp_img_free = (PFN_img_free)cad_resolve("ad_image_buffer_free");
  fp_free_string = (PFN_free_string)cad_resolve("ad_free_string");
  fp_last_error_message = (PFN_last_error_message)cad_resolve("ad_last_error_message");
  fp_last_error_suggestion = (PFN_last_error_suggestion)cad_resolve("ad_last_error_suggestion");
  fp_list_notifications = (PFN_list_notifications)cad_resolve("ad_list_notifications");
  fp_notif_list_count = (PFN_notif_list_count)cad_resolve("ad_notification_list_count");
  fp_notif_list_get = (PFN_notif_list_get)cad_resolve("ad_notification_list_get");
  fp_notif_list_free = (PFN_notif_list_free)cad_resolve("ad_notification_list_free");
  fp_dismiss_notification = (PFN_dismiss_notification)cad_resolve("ad_dismiss_notification");
  fp_dismiss_all_notifications = (PFN_dismiss_all_notifications)cad_resolve("ad_dismiss_all_notifications");
  fp_dismiss_all_free = (PFN_dismiss_all_free)cad_resolve("ad_dismiss_all_notifications_free");
  g_loaded = 1;
  return 1;
}

int cad_loaded(void){
  if (!cad_do_load()) return 0;
  if (!fp_init || !fp_abi_version) return 0;
  if (fp_abi_version() != AD_ABI_VERSION_MAJOR) return 0;
  return fp_init(AD_ABI_VERSION_MAJOR) == AD_RESULT_OK ? 1 : 0;
}

void cad_free_str(char* s){ if (s && fp_free_string) fp_free_string(s); }
void cad_free_cstr(char* s){ if (s) free(s); }

struct AdAdapter* cad_adapter_create(const char* session){
  if (!cad_do_load()) return NULL;
  if (session && *session) return fp_adapter_create_session ? fp_adapter_create_session(session) : NULL;
  return fp_adapter_create ? fp_adapter_create() : NULL;
}
void cad_adapter_destroy(struct AdAdapter* a){
  if (a && fp_adapter_destroy) fp_adapter_destroy(a);
}

AdResult cad_version(char** out){ if(!cad_do_load()||!fp_version) return AD_RESULT_ERR_INTERNAL; return fp_version(out); }
AdResult cad_status(const struct AdAdapter* a, char** out){ if(!cad_do_load()||!fp_status) return AD_RESULT_ERR_INTERNAL; return fp_status(a,out); }
AdResult cad_snapshot(const struct AdAdapter* a, const char* app, int32_t surface, uint8_t max_depth, int interactive_only, int compact, char** out){
  if(!cad_do_load()||!fp_snapshot) return AD_RESULT_ERR_INTERNAL;
  return fp_snapshot(a, app, surface, max_depth, interactive_only != 0, compact != 0, out);
}
AdResult cad_execute_by_ref(const struct AdAdapter* a, const char* ref, const struct AdAction* act, int32_t policy, char** out){
  if(!cad_do_load()||!fp_execute_by_ref) return AD_RESULT_ERR_INTERNAL; return fp_execute_by_ref(a,ref,act,policy,out);
}
AdResult cad_get_clipboard(const struct AdAdapter* a, char** out){ if(!cad_do_load()||!fp_get_clipboard) return AD_RESULT_ERR_INTERNAL; return fp_get_clipboard(a,out); }
AdResult cad_set_clipboard(const struct AdAdapter* a, const char* t){ if(!cad_do_load()||!fp_set_clipboard) return AD_RESULT_ERR_INTERNAL; return fp_set_clipboard(a,t); }
AdResult cad_clear_clipboard(const struct AdAdapter* a){ if(!cad_do_load()||!fp_clear_clipboard) return AD_RESULT_ERR_INTERNAL; return fp_clear_clipboard(a); }
AdResult cad_launch_app_exact(const struct AdAdapter* a, const char* id, uint64_t timeout, struct AdExactWindowInfo* out){
  if(!cad_do_load()||!fp_launch_app_exact) return AD_RESULT_ERR_INTERNAL; return fp_launch_app_exact(a,id,timeout,out);
}
AdResult cad_close_app(const struct AdAdapter* a, const char* id, int force){ if(!cad_do_load()||!fp_close_app) return AD_RESULT_ERR_INTERNAL; return fp_close_app(a,id,force!=0); }
AdResult cad_wait(const struct AdAdapter* a, const struct AdWaitArgs* args, char** out){ if(!cad_do_load()||!fp_wait) return AD_RESULT_ERR_INTERNAL; return fp_wait(a,args,out); }

// 简单 JSON 转义（应用名/标题里可能出现的引号、反斜杠、换行）。
static void cad_json_esc(char* dst, const char* src, int cap){
  int j = 0;
  for (int i = 0; src[i] && j + 2 < cap; i++){
    unsigned char c = (unsigned char)src[i];
    if (c == '"' || c == '\\'){ dst[j++] = '\\'; dst[j++] = (char)c; }
    else if (c == '\n'){ dst[j++] = '\\'; dst[j++] = 'n'; }
    else if (c == '\r'){ dst[j++] = '\\'; dst[j++] = 'r'; }
    else if (c < 0x20){ /* 丢弃控制字符 */ }
    else dst[j++] = (char)c;
  }
  dst[j] = 0;
}

char* cad_list_apps_json(const struct AdAdapter* a){
  if (!cad_do_load() || !fp_list_apps) return NULL;
  struct AdAppList* list = NULL;
  if (fp_list_apps(a, &list) != AD_RESULT_OK || !list) return NULL;
  uint32_t n = fp_app_list_count(list);
  int cap = (int)(n * 512) + 32;
  char* buf = (char*)malloc(cap > 0 ? cap : 32);
  if (!buf){ fp_app_list_free(list); return NULL; }
  int len = snprintf(buf, cap, "{\"apps\":[");
  char tmp[1024];
  for (uint32_t i = 0; i < n; i++){
    const struct AdAppInfo* info = fp_app_list_get(list, i);
    if (!info) continue;
    char name[512]; name[0]=0;
    char bid[512]; bid[0]=0;
    cad_json_esc(name, info->name ? info->name : "", 512);
    cad_json_esc(bid, info->bundle_id ? info->bundle_id : "", 512);
    snprintf(tmp, sizeof(tmp), "%s{\"name\":\"%s\",\"pid\":%u,\"bundle_id\":\"%s\"}",
      (len > (int)strlen("{\"apps\":[")) ? "," : "", name, info->pid, bid);
    if (len + (int)strlen(tmp) < cap) { strcat(buf, tmp); len += (int)strlen(tmp); }
  }
  strcat(buf, "]}");
  fp_app_list_free(list);
  return buf;
}

char* cad_list_displays_json(const struct AdAdapter* a){
  if (!cad_do_load() || !fp_list_displays) return NULL;
  struct AdDisplayList* list = NULL;
  if (fp_list_displays(a, &list) != AD_RESULT_OK || !list) return NULL;
  uint32_t n = fp_display_list_count(list);
  int cap = (int)(n * 256) + 32;
  char* buf = (char*)malloc(cap > 0 ? cap : 32);
  if (!buf){ fp_display_list_free(list); return NULL; }
  int len = snprintf(buf, cap, "{\"displays\":[");
  char tmp[512];
  for (uint32_t i = 0; i < n; i++){
    const struct AdDisplayInfo* d = fp_display_list_get(list, i);
    if (!d) continue;
    snprintf(tmp, sizeof(tmp),
      "%s{\"id\":\"%s\",\"x\":%g,\"y\":%g,\"width\":%g,\"height\":%g,\"is_primary\":%s,\"scale\":%g}",
      (len > (int)strlen("{\"displays\":[")) ? "," : "",
      d->id ? d->id : "", d->bounds.x, d->bounds.y, d->bounds.width, d->bounds.height,
      d->is_primary ? "true" : "false", d->scale);
    if (len + (int)strlen(tmp) < cap) { strcat(buf, tmp); len += (int)strlen(tmp); }
  }
  strcat(buf, "]}");
  fp_display_list_free(list);
  return buf;
}

char* cad_list_notifications_json(const struct AdAdapter* a, const char* app_filter, uint32_t limit){
  if (!cad_do_load() || !fp_list_notifications) return NULL;
  struct AdNotificationFilter f;
  memset(&f, 0, sizeof(f));
  f.app = app_filter && *app_filter ? app_filter : NULL;
  f.has_limit = (limit > 0);
  f.limit = limit;
  struct AdNotificationList* list = NULL;
  if (fp_list_notifications(a, &f, &list) != AD_RESULT_OK || !list) return NULL;
  uint32_t n = fp_notif_list_count(list);
  int cap = (int)(n * 512) + 32;
  char* buf = (char*)malloc(cap > 0 ? cap : 32);
  if (!buf){ fp_notif_list_free(list); return NULL; }
  int len = snprintf(buf, cap, "{\"notifications\":[");
  char tmp[1024]; char at[512]; char bt[2048]; char ac[1024];
  for (uint32_t i = 0; i < n; i++){
    const struct AdNotificationInfo* info = fp_notif_list_get(list, i);
    if (!info) continue;
    at[0]=0; bt[0]=0; ac[0]=0;
    cad_json_esc(at, info->app_name ? info->app_name : "", 512);
    cad_json_esc(bt, info->body ? info->body : "", 2048);
    if (info->action_count > 0 && info->actions){
      int al = 0;
      al += snprintf(ac, sizeof(ac), "[");
      for (uint32_t k = 0; k < info->action_count && al < (int)sizeof(ac)-2; k++){
        char one[256]; one[0]=0; cad_json_esc(one, info->actions[k] ? info->actions[k] : "", 256);
        al += snprintf(ac+al, sizeof(ac)-al, "%s\"%s\"", al > 1 ? "," : "", one);
      }
      al += snprintf(ac+al, sizeof(ac)-al, "]");
    } else { snprintf(ac, sizeof(ac), "[]"); }
    snprintf(tmp, sizeof(tmp),
      "%s{\"index\":%u,\"app\":\"%s\",\"title\":\"%s\",\"body\":\"%s\",\"actions\":%s}",
      (len > (int)strlen("{\"notifications\":[")) ? "," : "",
      info->index, at, info->title ? info->title : "", bt, ac);
    if (len + (int)strlen(tmp) < cap) { strcat(buf, tmp); len += (int)strlen(tmp); }
  }
  strcat(buf, "]}");
  fp_notif_list_free(list);
  return buf;
}

AdResult cad_dismiss_notification(const struct AdAdapter* a, uint32_t index, const char* app_filter, const char* expected_app, const char* expected_title){
  if (!cad_do_load() || !fp_dismiss_notification) return AD_RESULT_ERR_INTERNAL;
  return fp_dismiss_notification(a, index, app_filter, expected_app, expected_title);
}

char* cad_dismiss_all_json(const struct AdAdapter* a, const char* app_filter){
  if (!cad_do_load() || !fp_dismiss_all_notifications) return NULL;
  struct AdNotificationList* dismissed = NULL;
  struct AdNotificationList* failed = NULL;
  AdResult r = fp_dismiss_all_notifications(a, app_filter && *app_filter ? app_filter : NULL, &dismissed, &failed);
  uint32_t dn = dismissed ? fp_notif_list_count(dismissed) : 0;
  uint32_t fn = failed ? fp_notif_list_count(failed) : 0;
  int cap = 128;
  char* buf = (char*)malloc(cap);
  if (!buf){ if (dismissed) fp_notif_list_free(dismissed); if (failed) fp_notif_list_free(failed); return NULL; }
  snprintf(buf, cap, "{\"ok\":%s,\"dismissed\":%u,\"failed\":%u}", r == AD_RESULT_OK ? "true":"false", dn, fn);
  if (dismissed) fp_notif_list_free(dismissed);
  if (failed) fp_notif_list_free(failed);
  return buf;
}

char* cad_screenshot_to_file(const struct AdAdapter* a, int32_t kind, uint64_t screen_index, const char* out_path){
  if (!cad_do_load() || !fp_screenshot || !fp_img_data) return NULL;
  struct AdScreenshotTarget t;
  memset(&t, 0, sizeof(t));
  t.kind = kind;
  t.screen_index = screen_index;
  struct AdImageBuffer* buf = NULL;
  if (fp_screenshot(a, &t, &buf) != AD_RESULT_OK || !buf) return NULL;
  const uint8_t* data = fp_img_data(buf);
  uint64_t sz = fp_img_size(buf);
  char* err = NULL;
  FILE* f = fopen(out_path, "wb");
  if (!f){ err = (char*)malloc(64); snprintf(err, 64, "无法打开输出文件"); fp_img_free(buf); return err; }
  size_t wrote = fwrite(data, 1, (size_t)sz, f);
  fclose(f);
  if (wrote != (size_t)sz){ err = (char*)malloc(64); snprintf(err, 64, "截图写出不完整"); }
  fp_img_free(buf);
  return err;
}

char* cad_last_error(void){
  if (!fp_last_error_message) return NULL;
  const char* msg = fp_last_error_message();
  if (!msg) return NULL;
  const char* sug = fp_last_error_suggestion ? fp_last_error_suggestion() : NULL;
  int cap = (int)strlen(msg) + (sug ? (int)strlen(sug) : 0) + 64;
  char* buf = (char*)malloc(cap);
  if (!buf) return NULL;
  snprintf(buf, cap, "%s%s%s", msg, sug ? " | 建议: " : "", sug ? sug : "");
  return buf;
}

#endif // _WIN32
