#ifndef AD_LOADER_H
#define AD_LOADER_H

#include "agent_desktop.h"
#include <windows.h>
#include <stdlib.h>
#include <string.h>
#include <stdio.h>

#ifdef __cplusplus
extern "C" {
#endif

// 运行时动态加载 agent_desktop_ffi.dll 后的封装接口（供 Go 侧 cgo 调用）。
// bool 参数统一用 int 暴露给 cgo，避免 _Bool 的细节差异。

int cad_loaded(void);
struct AdAdapter* cad_adapter_create(const char* session);
void cad_adapter_destroy(struct AdAdapter* a);

AdResult cad_version(char** out);
AdResult cad_status(const struct AdAdapter* a, char** out);
AdResult cad_snapshot(const struct AdAdapter* a, const char* app, int32_t surface,
                      uint8_t max_depth, int interactive_only, int compact, char** out);
AdResult cad_execute_by_ref(const struct AdAdapter* a, const char* ref,
                            const struct AdAction* act, int32_t policy, char** out);
AdResult cad_get_clipboard(const struct AdAdapter* a, char** out);
AdResult cad_set_clipboard(const struct AdAdapter* a, const char* t);
AdResult cad_clear_clipboard(const struct AdAdapter* a);
AdResult cad_launch_app_exact(const struct AdAdapter* a, const char* id, uint64_t timeout,
                              struct AdExactWindowInfo* out);
AdResult cad_close_app(const struct AdAdapter* a, const char* id, int force);
AdResult cad_wait(const struct AdAdapter* a, const struct AdWaitArgs* args, char** out);

void  cad_free_str(char* s);
void  cad_free_cstr(char* s);
char* cad_last_error(void);

char* cad_list_apps_json(const struct AdAdapter* a);
char* cad_list_displays_json(const struct AdAdapter* a);
char* cad_list_notifications_json(const struct AdAdapter* a, const char* app_filter, uint32_t limit);
AdResult cad_dismiss_notification(const struct AdAdapter* a, uint32_t index, const char* app_filter, const char* expected_app, const char* expected_title);
char* cad_dismiss_all_json(const struct AdAdapter* a, const char* app_filter);
char* cad_screenshot_to_file(const struct AdAdapter* a, int32_t kind, uint64_t screen_index,
                             const char* out_path);

#ifdef __cplusplus
}
#endif

#endif
