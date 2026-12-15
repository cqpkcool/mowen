  // ==================================================== Function Graph 内置模板（2026-11-09）
  // 与 17-function-graph.js 同属主 IIFE；按分片名排序本片在前，只放数据 + 纯函数，
  // 载入动作、树与弹窗都在 17 里调 fgPresetById / fgPresetGroups / fgPresetGraph。
  //
  // ⚠ FG_PRESETS 必须是**合法 JSON**（键全带引号、无注释、无尾逗号，数组以独立一行 `];` 收尾）：
  //   src/internal/web/function_graph_presets_test.go 会直接 json.Unmarshal 这段，钉数量、
  //   结构、连线端点、无环与工具名。要加模板就照抄一格，别改成 JS 对象字面量写法。
  // 每格 = 一张可直接载入并离线跑通的图：nodes 顺序即执行顺序，edges 用节点下标 [from,to]，
  // 坐标由 fgPresetGraph 统一排（4 列网格，节点宽 172、步进 210，不会互相压住）。
  // params 里的键必须与该工具 schema 的 properties 同名；${input.text} / ${upstream} 是运行期模板。
  var FG_PRESETS = [
    {"id":"ocr_image","group":"图像与 OCR","name":"读取图片进行 OCR 识别","desc":"给一张图片路径，识别整段文字并返回文本","input":"D:/demo/shot.png","nodes":[{"kind":"input","label":"图片路径","value":"D:/demo/shot.png"},{"kind":"tool","ref":"image_ocr","label":"OCR 识别","params":{"path":"${input.text}"}},{"kind":"output","label":"识别文本"}],"edges":[[0,1],[1,2]]},
    {"id":"ocr_desktop","group":"图像与 OCR","name":"桌面截图文字块识别","desc":"对已有截图做分块 OCR，返回每个文本块与坐标","input":"D:/demo/screen.png","nodes":[{"kind":"input","label":"截图路径","value":"D:/demo/screen.png"},{"kind":"tool","ref":"desktop_ocr","label":"文本块 OCR","params":{"path":"${input.text}"}},{"kind":"output","label":"文本块"}],"edges":[[0,1],[1,2]]},
    {"id":"image_info_resize","group":"图像与 OCR","name":"查图片信息再缩放","desc":"先读尺寸格式，再按目标宽高缩放另存","input":"D:/demo/photo.jpg","nodes":[{"kind":"input","label":"原图路径","value":"D:/demo/photo.jpg"},{"kind":"tool","ref":"image_info","label":"读取图片信息","params":{"path":"${input.text}"}},{"kind":"tool","ref":"image_resize","label":"缩放另存","params":{"input_path":"${input.text}","output_path":"D:/demo/small.jpg","width":"800","height":"600"}},{"kind":"output","label":"输出路径"}],"edges":[[0,1],[1,2],[2,3]]},
    {"id":"screenshot_ocr","group":"图像与 OCR","name":"全屏截图后识别文字","desc":"截一张全屏图，把截图结果直接交给 OCR","input":"D:/demo/screen.png","nodes":[{"kind":"input","label":"截图保存位置","value":"D:/demo/screen.png"},{"kind":"tool","ref":"desktop_screenshot","label":"全屏截图","params":{"path":"${input.text}"}},{"kind":"tool","ref":"image_ocr","label":"识别截图","params":{"path":"${upstream}"}},{"kind":"output","label":"屏幕文字"}],"edges":[[0,1],[1,2],[2,3]]},
    {"id":"image_compress_convert","group":"图像与 OCR","name":"压缩图片并转格式","desc":"先按质量压缩，再把结果统一转成另一种格式","input":"D:/demo/raw.png","nodes":[{"kind":"input","label":"原图路径","value":"D:/demo/raw.png"},{"kind":"tool","ref":"image_compress","label":"压缩","params":{"input_path":"${input.text}","output_path":"D:/demo/c.jpg","quality":"80"}},{"kind":"tool","ref":"image_convert","label":"转格式","params":{"input_path":"D:/demo/c.jpg","output_path":"D:/demo/c.webp"}},{"kind":"output","label":"转换结果"}],"edges":[[0,1],[1,2],[2,3]]},
    {"id":"doc_read_extract","group":"文档与办公","name":"读 Office 文档并提纯文本","desc":"把 docx/xlsx/pptx 读成结构化 Markdown，再抽纯文本","input":"D:/demo/report.docx","nodes":[{"kind":"input","label":"文档路径","value":"D:/demo/report.docx"},{"kind":"tool","ref":"doc_read","label":"结构化读取","params":{"path":"${input.text}","max_blocks":"200"}},{"kind":"tool","ref":"doc_extract_text","label":"提取纯文本","params":{"path":"${input.text}","max_chars":"5000"}},{"kind":"output","label":"文档正文"}],"edges":[[0,1],[1,2],[2,3]]},
    {"id":"pdf_pages_markdown","group":"文档与办公","name":"查 PDF 页数并转 Markdown","desc":"先取页数，再把整份 PDF 转成结构化 Markdown","input":"D:/demo/paper.pdf","nodes":[{"kind":"input","label":"PDF 路径","value":"D:/demo/paper.pdf"},{"kind":"tool","ref":"pdf_page_count","label":"页数","params":{"path":"${input.text}"}},{"kind":"tool","ref":"pdf_to_markdown","label":"转 Markdown","params":{"path":"${input.text}"}},{"kind":"output","label":"Markdown"}],"edges":[[0,1],[1,2],[2,3]]},
    {"id":"markdown_word_read","group":"文档与办公","name":"Markdown 写 Word 再读回","desc":"用一段 Markdown 生成 .docx，再读回校验内容","input":"# 标题\n\n正文内容","nodes":[{"kind":"input","label":"Markdown 文本","value":"# 标题\n\n正文内容"},{"kind":"tool","ref":"doc_write","label":"生成 Word","params":{"markdown":"${input.text}","path":"D:/demo/doc.docx","title":"示例文档"}},{"kind":"tool","ref":"doc_read","label":"读回校验","params":{"path":"D:/demo/doc.docx"}},{"kind":"output","label":"读回内容"}],"edges":[[0,1],[1,2],[2,3]]},
    {"id":"pdf_merge_compress","group":"文档与办公","name":"合并 PDF 再压缩","desc":"多份 PDF 合成一份，再压掉未引用对象减小体积","input":"D:/demo/a.pdf,D:/demo/b.pdf","nodes":[{"kind":"input","label":"PDF 路径列表","value":"D:/demo/a.pdf,D:/demo/b.pdf"},{"kind":"tool","ref":"pdf_merge","label":"合并","params":{"input_paths":"${input.text}","output_path":"D:/demo/merged.pdf"}},{"kind":"tool","ref":"pdf_compress","label":"压缩","params":{"input_path":"D:/demo/merged.pdf","output_path":"D:/demo/small.pdf"}},{"kind":"output","label":"压缩结果"}],"edges":[[0,1],[1,2],[2,3]]},
    {"id":"video_info_frames","group":"音视频","name":"读视频信息并按间隔抽帧","desc":"先拿时长与分辨率，再每 5 秒抽一张图","input":"D:/demo/movie.mp4","nodes":[{"kind":"input","label":"视频路径","value":"D:/demo/movie.mp4"},{"kind":"tool","ref":"video_info","label":"视频信息","params":{"path":"${input.text}"}},{"kind":"tool","ref":"video_extract_frames","label":"抽帧","params":{"input_path":"${input.text}","output_dir":"D:/demo/frames","interval_secs":"5"}},{"kind":"output","label":"帧目录"}],"edges":[[0,1],[1,2],[2,3]]},
    {"id":"video_cut_gif","group":"音视频","name":"截取视频片段转 GIF","desc":"截前 5 秒，再把片段转成小尺寸 GIF","input":"D:/demo/movie.mp4","nodes":[{"kind":"input","label":"视频路径","value":"D:/demo/movie.mp4"},{"kind":"tool","ref":"video_cut","label":"截取片段","params":{"input_path":"${input.text}","start_sec":"0","end_sec":"5","output_path":"D:/demo/clip.mp4"}},{"kind":"tool","ref":"video_to_gif","label":"转 GIF","params":{"input_path":"D:/demo/clip.mp4","output_path":"D:/demo/clip.gif","fps":"10","scale":"480"}},{"kind":"output","label":"GIF 路径"}],"edges":[[0,1],[1,2],[2,3]]},
    {"id":"audio_extract_convert","group":"音视频","name":"提取音轨并转码","desc":"从视频抽出 mp3 音轨，再转成 wav","input":"D:/demo/movie.mp4","nodes":[{"kind":"input","label":"视频路径","value":"D:/demo/movie.mp4"},{"kind":"tool","ref":"video_extract_audio","label":"提取音轨","params":{"input_path":"${input.text}","format":"mp3","output_path":"D:/demo/audio.mp3"}},{"kind":"tool","ref":"audio_convert","label":"转码","params":{"input_path":"D:/demo/audio.mp3","output_path":"D:/demo/audio.wav","bitrate":"128k"}},{"kind":"output","label":"音频路径"}],"edges":[[0,1],[1,2],[2,3]]},
    {"id":"browser_open_extract","group":"浏览器自动化","name":"打开网页并提取正文","desc":"导航到 URL，抽取去掉导航广告后的可读文本","input":"https://example.com","nodes":[{"kind":"input","label":"网页 URL","value":"https://example.com"},{"kind":"tool","ref":"browser_navigate","label":"打开页面","params":{"url":"${input.text}"}},{"kind":"tool","ref":"browser_extract","label":"提取正文","params":{"max_chars":"4000"}},{"kind":"output","label":"页面正文"}],"edges":[[0,1],[1,2],[2,3]]},
    {"id":"browser_screenshot_ocr","group":"浏览器自动化","name":"网页截图后 OCR","desc":"打开页面截图，再识别截图里的文字","input":"https://example.com","nodes":[{"kind":"input","label":"网页 URL","value":"https://example.com"},{"kind":"tool","ref":"browser_navigate","label":"打开页面","params":{"url":"${input.text}"}},{"kind":"tool","ref":"browser_screenshot","label":"网页截图","params":{"path":"D:/demo/page.png"}},{"kind":"tool","ref":"image_ocr","label":"识别截图","params":{"path":"${upstream}"}},{"kind":"output","label":"页面文字"}],"edges":[[0,1],[1,2],[2,3],[3,4]]},
    {"id":"browser_search_extract","group":"浏览器自动化","name":"打开网页输入关键词再取正文","desc":"导航 → 在输入框打字 → 抽取页面结果文本","input":"https://example.com","nodes":[{"kind":"input","label":"网页 URL","value":"https://example.com"},{"kind":"tool","ref":"browser_navigate","label":"打开页面","params":{"url":"${input.text}"}},{"kind":"tool","ref":"browser_type","label":"输入关键词","params":{"selector":"#q","text":"function graph"}},{"kind":"tool","ref":"browser_extract","label":"提取结果","params":{"max_chars":"2000"}},{"kind":"output","label":"结果文本"}],"edges":[[0,1],[1,2],[2,3],[3,4]]},
    {"id":"desktop_window_ocr","group":"桌面与 UI","name":"按标题截窗口并识别文字","desc":"按窗口标题截图，再对这张图做分块 OCR","input":"记事本","nodes":[{"kind":"input","label":"窗口标题","value":"记事本"},{"kind":"tool","ref":"desktop_window_screenshot","label":"窗口截图","params":{"title":"${input.text}","path":"D:/demo/win.png"}},{"kind":"tool","ref":"desktop_ocr","label":"识别窗口","params":{"path":"${upstream}"}},{"kind":"output","label":"窗口文字"}],"edges":[[0,1],[1,2],[2,3]]},
    {"id":"desktop_perceive_vision","group":"桌面与 UI","name":"截屏感知再交给视觉模型","desc":"全屏截图 → 桌面感知 → 带提示词问视觉模型","input":"D:/demo/screen.png","nodes":[{"kind":"input","label":"截图保存位置","value":"D:/demo/screen.png"},{"kind":"tool","ref":"desktop_screenshot","label":"全屏截图","params":{"path":"${input.text}"}},{"kind":"tool","ref":"desktop_perceive","label":"桌面感知","params":{"path":"${upstream}"}},{"kind":"tool","ref":"desktop_vision","label":"视觉问答","params":{"path":"${input.text}","prompt":"描述这张截图里的主要内容"}},{"kind":"output","label":"画面描述"}],"edges":[[0,1],[1,2],[2,3],[3,4]]},
    {"id":"uia_dump_find","group":"桌面与 UI","name":"抓 UIA 控件树再筛按钮","desc":"按窗口标题抓控件树，再按类型找出可点元素","input":"记事本","nodes":[{"kind":"input","label":"窗口标题","value":"记事本"},{"kind":"tool","ref":"uia_dump_tree","label":"抓控件树","params":{"title":"${input.text}","max_depth":"6","max_nodes":"200"}},{"kind":"tool","ref":"uia_find_elements","label":"筛按钮","params":{"title":"${input.text}","control_type":"Button","limit":"20"}},{"kind":"output","label":"元素列表"}],"edges":[[0,1],[1,2],[2,3]]},
    {"id":"find_tools_grep","group":"检索与文件","name":"按关键词找工具再检索代码","desc":"先用元工具查可用工具，再在工作区检索同一关键词","input":"ocr","nodes":[{"kind":"input","label":"检索关键词","value":"ocr"},{"kind":"tool","ref":"find_tools","label":"查工具","params":{"query":"${input.text}","limit":"10","names_only":"true"}},{"kind":"tool","ref":"grep","label":"检索代码","params":{"pattern":"${input.text}","head_limit":"20","output_mode":"content"}},{"kind":"output","label":"命中行"}],"edges":[[0,1],[1,2],[2,3]]},
    {"id":"dir_list_read","group":"检索与文件","name":"列目录再读回文件","desc":"先看目录里有什么，再读取上游给出的文件","input":"D:/demo","nodes":[{"kind":"input","label":"目录路径","value":"D:/demo"},{"kind":"tool","ref":"list_dir","label":"列目录","params":{"target_directory":"${input.text}","depth":"1"}},{"kind":"tool","ref":"read_file","label":"读文件","params":{"target_file":"${upstream}","limit":"100"}},{"kind":"output","label":"文件内容"}],"edges":[[0,1],[1,2],[2,3]]},
    {"id":"file_read_replace","group":"检索与文件","name":"读文件再替换文本","desc":"先读一遍原文，再把 TODO 批量替换成 DONE","input":"D:/demo/notes.txt","nodes":[{"kind":"input","label":"文件路径","value":"D:/demo/notes.txt"},{"kind":"tool","ref":"read_file","label":"读原文","params":{"target_file":"${input.text}","limit":"200"}},{"kind":"tool","ref":"search_replace","label":"替换","params":{"file_path":"${input.text}","old_string":"TODO","new_string":"DONE","replace_all":"false"}},{"kind":"output","label":"替换结果"}],"edges":[[0,1],[1,2],[2,3]]},
    {"id":"wechat_read_history","group":"消息与协作","name":"读微信新消息再取会话上下文","desc":"只读链路：先拉新消息，再按客户取最近会话历史","input":"wxid_demo","nodes":[{"kind":"input","label":"客户 ID","value":"wxid_demo"},{"kind":"tool","ref":"wechat_read_messages","label":"读新消息","params":{"limit":"20","since_ts":"0"}},{"kind":"tool","ref":"wechat_get_history","label":"取上下文","params":{"peer_id":"${input.text}","n":"20"}},{"kind":"output","label":"会话历史"}],"edges":[[0,1],[1,2],[2,3]]},
    {"id":"ocr_llm_summary","group":"大模型链路","name":"OCR 识别后让模型整理摘要","desc":"图片 OCR 的文字整段交给「摘要提炼」角色，产出中文要点","input":"D:/demo/shot.png","nodes":[{"kind":"input","label":"图片路径","value":"D:/demo/shot.png"},{"kind":"tool","ref":"image_ocr","label":"OCR 识别","params":{"path":"${input.text}"}},{"kind":"llm","ref":"summarize","label":"摘要提炼","system":"你是一名文档摘要员。只使用给定文本里的信息，输出简洁的中文要点。","prompt":"下面是 OCR 识别出的文字，请提炼为 3 条要点：\n\n${upstream}"},{"kind":"output","label":"中文要点"}],"edges":[[0,1],[1,2],[2,3]]},
    {"id":"doc_llm_minutes","group":"大模型链路","name":"读文档后按系统角色写纪要","desc":"抽取文档正文，交给「会议秘书」角色写成纪要","input":"D:/demo/report.docx","nodes":[{"kind":"input","label":"文档路径","value":"D:/demo/report.docx"},{"kind":"tool","ref":"doc_extract_text","label":"提取正文","params":{"path":"${input.text}","max_chars":"5000"}},{"kind":"llm","ref":"assistant","label":"会议秘书","system":"你是一名会议秘书，只依据给定材料写纪要，不补充材料里没有的事实。","prompt":"请把下面的正文整理成「结论 / 待办 / 风险」三段纪要：\n\n【上个节点产出】\n${upstream}"},{"kind":"output","label":"纪要"}],"edges":[[0,1],[1,2],[2,3]]},
    {"id":"browser_llm_brief","group":"大模型链路","name":"网页正文交给模型写摘要","desc":"打开网页抽正文，再让「摘要提炼」角色压成三条要点","input":"https://example.com","nodes":[{"kind":"input","label":"网页 URL","value":"https://example.com"},{"kind":"tool","ref":"browser_navigate","label":"打开页面","params":{"url":"${input.text}"}},{"kind":"tool","ref":"browser_extract","label":"提取正文","params":{"max_chars":"4000"}},{"kind":"llm","ref":"rewrite","label":"中文改写","system":"你是一名资深中文编辑，改写时保持事实不变、语气专业克制。","prompt":"请把下面这段网页正文改写成通顺、简明的中文简报：\n\n${upstream}"},{"kind":"output","label":"中文简报"}],"edges":[[0,1],[1,2],[2,3],[3,4]]},
    {"id":"file_llm_json","group":"大模型链路","name":"读文件让模型抽成 JSON","desc":"读出原文，交给「结构化抽取」角色输出 JSON 对象","input":"D:/demo/notes.txt","nodes":[{"kind":"input","label":"文件路径","value":"D:/demo/notes.txt"},{"kind":"tool","ref":"read_file","label":"读原文","params":{"target_file":"${input.text}","limit":"200"}},{"kind":"llm","ref":"extract","label":"结构化抽取","system":"你是一个信息抽取器。只输出合法 JSON，不要输出解释、代码块或多余文字。","prompt":"从下面这份文件内容里抽取关键字段，输出一个 JSON 对象：\n\n${upstream}"},{"kind":"output","label":"JSON 对象"}],"edges":[[0,1],[1,2],[2,3]]},
    {"id":"ocr_summary_gate","group":"条件分支","name":"OCR 摘要按关键词分流归档","desc":"OCR → 模型摘要 → 判断有无要点：命中归档摘要，未命中写复核稿，两路汇到同一出口","input":"D:/demo/shot.png","nodes":[{"kind":"input","label":"图片路径","value":"D:/demo/shot.png"},{"kind":"tool","ref":"image_ocr","label":"OCR 识别","params":{"path":"${input.text}"}},{"kind":"llm","ref":"summarize","label":"摘要提炼","system":"你是一名文档摘要员。只使用给定文本里的信息，输出简洁的中文要点。","prompt":"把下面的 OCR 文字提炼为 3 条要点：\n\n${upstream}"},{"kind":"condition","label":"含要点？","field":"","op":"contains","value":"要点"},{"kind":"tool","ref":"doc_write","label":"归档摘要","params":{"markdown":"${upstream}","path":"D:/demo/summary.docx","title":"OCR 摘要"}},{"kind":"tool","ref":"doc_write","label":"写复核稿","params":{"markdown":"识别结果待人工复核","path":"D:/demo/review.docx","title":"复核稿"}},{"kind":"output","label":"归档结果"}],"edges":[[0,1],[1,2],[2,3],[3,4],[3,5],[4,6],[5,6]]},
    {"id":"file_llm_json_route","group":"条件分支","name":"模型抽取结果按 error 分流","desc":"读文件 → 模型抽 JSON → 判断有无 error：有则检索错误，无则写归档","input":"D:/demo/notes.txt","nodes":[{"kind":"input","label":"文件路径","value":"D:/demo/notes.txt"},{"kind":"tool","ref":"read_file","label":"读原文","params":{"target_file":"${input.text}","limit":"200"}},{"kind":"llm","ref":"extract","label":"结构化抽取","system":"你是一个信息抽取器。只输出合法 JSON，不要输出解释、代码块或多余文字。","prompt":"从下面这份文件内容里抽取关键字段，只输出 JSON 对象：\n\n${upstream}"},{"kind":"condition","label":"含 error？","field":"","op":"contains","value":"error"},{"kind":"tool","ref":"grep","label":"检索错误","params":{"pattern":"error","head_limit":"20","output_mode":"content"}},{"kind":"tool","ref":"doc_write","label":"归档成功","params":{"markdown":"抽取结果已归档","path":"D:/demo/ok.md","title":"抽取成功"}},{"kind":"output","label":"处理结果"}],"edges":[[0,1],[1,2],[2,3],[3,4],[3,5],[4,6],[5,6]]},
    {"id":"text_length_gate","group":"条件分支","name":"正文长度过阈值才归档","desc":"提取文档正文后按 chars 字段判断长度：够长归档，不够只检索留痕","input":"D:/demo/report.docx","nodes":[{"kind":"input","label":"文档路径","value":"D:/demo/report.docx"},{"kind":"tool","ref":"doc_extract_text","label":"提取正文","params":{"path":"${input.text}","max_chars":"5000"}},{"kind":"condition","label":"正文够长？","field":"chars","op":"gt","value":"100"},{"kind":"tool","ref":"doc_write","label":"归档长文","params":{"markdown":"${upstream}","path":"D:/demo/long.md","title":"长文"}},{"kind":"tool","ref":"grep","label":"检索留痕","params":{"pattern":"正文","head_limit":"20","output_mode":"content"}},{"kind":"output","label":"处理结果"}],"edges":[[0,1],[1,2],[2,3],[2,4],[3,5],[4,5]]},
    {"id":"xhs_login_qrcode","group":"小红书自动化","name":"扫码登录小红书并验证","desc":"取登录二维码（扫码后 cookies 自动落盘，下次免扫），再检查登录状态确认成功","input":"点运行测试获取二维码，用小红书 App 扫码（cookies 自动保存，下次免扫码）","nodes":[{"kind":"input","label":"登录说明","value":"点运行测试获取二维码，用小红书 App 扫码"},{"kind":"tool","ref":"xhs_get_login_qrcode","label":"取登录二维码","params":{}},{"kind":"tool","ref":"xhs_check_login_status","label":"检查登录状态","params":{}},{"kind":"output","label":"登录结果"}],"edges":[[0,1],[1,2],[2,3]]},
    {"id":"xhs_search","group":"小红书自动化","name":"按关键词搜索小红书笔记","desc":"输入关键词搜笔记，返回笔记 ID、标题、作者、点赞收藏评论数（含 xsec_token）","input":"穿搭","nodes":[{"kind":"input","label":"搜索关键词","value":"穿搭"},{"kind":"tool","ref":"xhs_search_feeds","label":"搜索笔记","params":{"keyword":"${input.text}"}},{"kind":"output","label":"搜索结果"}],"edges":[[0,1],[1,2]]},
    {"id":"xhs_check_login","group":"小红书自动化","name":"检查小红书登录状态","desc":"只读：返回是否已登录及当前账号昵称/ID；发布、点赞前先跑这张确认会话有效","input":"点运行测试检查当前小红书登录状态","nodes":[{"kind":"input","label":"运行说明","value":"点运行测试检查当前小红书登录状态"},{"kind":"tool","ref":"xhs_check_login_status","label":"检查登录状态","params":{}},{"kind":"output","label":"登录状态"}],"edges":[[0,1],[1,2]]},
    {"id":"xhs_list_feeds","group":"小红书自动化","name":"拉取首页推荐流","desc":"只读：获取首页推荐笔记流（需先扫码登录）","input":"点运行测试拉取首页推荐流（需先扫码登录）","nodes":[{"kind":"input","label":"运行说明","value":"点运行测试拉取首页推荐流"},{"kind":"tool","ref":"xhs_list_feeds","label":"推荐流","params":{}},{"kind":"output","label":"推荐笔记"}],"edges":[[0,1],[1,2]]},
    {"id":"xhs_my_profile","group":"小红书自动化","name":"查看我的主页笔记","desc":"只读：获取当前登录用户的笔记列表；把入口值改成 fav/liked 可看收藏/点赞","input":"note","nodes":[{"kind":"input","label":"主页 tab（note/fav/liked）","value":"note"},{"kind":"tool","ref":"xhs_get_my_profile","label":"我的主页","params":{"tab":"${input.text}"}},{"kind":"output","label":"主页信息"}],"edges":[[0,1],[1,2]]},
    {"id":"xhs_notifications","group":"小红书自动化","name":"读取小红书通知","desc":"只读：拉通知列表；入口值改 likes/connections 切换赞藏/新增关注分区","input":"mentions","nodes":[{"kind":"input","label":"通知分区（mentions/likes/connections）","value":"mentions"},{"kind":"tool","ref":"xhs_list_notifications","label":"通知列表","params":{"tab":"${input.text}","limit":"20"}},{"kind":"output","label":"通知"}],"edges":[[0,1],[1,2]]},
    {"id":"xhs_feed_detail","group":"小红书自动化","name":"读取笔记详情","desc":"只读：按 feed_id 与 xsec_token 取正文、图片、点赞收藏评论数（令牌从搜索结果里复制）","input":"从搜索结果里复制笔记 feed_id","nodes":[{"kind":"input","label":"笔记 feed_id","value":"从搜索结果里复制笔记 feed_id"},{"kind":"tool","ref":"xhs_get_feed_detail","label":"笔记详情","params":{"feed_id":"${input.text}","xsec_token":"从搜索结果里复制 xsec_token"}},{"kind":"output","label":"笔记详情"}],"edges":[[0,1],[1,2]]},
    {"id":"xhs_publish_image","group":"小红书自动化","name":"发布图文笔记","desc":"把入口换成标题、正文与本地图片路径后发布；标签放 tags，需先扫码登录","input":"我的小红书标题","nodes":[{"kind":"input","label":"标题（≤20字）","value":"我的小红书标题"},{"kind":"tool","ref":"xhs_publish_content","label":"发布图文","params":{"title":"${input.text}","content":"正文内容，标签统一放 tags","images":"[\"D:/demo/cover.jpg\"]","tags":"[\"日常\"]"}},{"kind":"output","label":"发布结果"}],"edges":[[0,1],[1,2]]},
    {"id":"xhs_delete_comment","group":"小红书自动化","name":"删除自己的评论","desc":"删除自己在某篇笔记下的一条评论（只能删自己的）。入口填 feed_id，在节点参数里替换 xsec_token 与 comment_id；删除后校验评论从页面消失","input":"填笔记 feed_id（从搜索结果复制）","nodes":[{"kind":"input","label":"笔记 feed_id","value":"填笔记 feed_id（从搜索结果复制）"},{"kind":"tool","ref":"xhs_delete_comment","label":"删除评论","params":{"feed_id":"${input.text}","xsec_token":"从搜索结果复制 xsec_token","comment_id":"填要删除的评论 ID（从笔记详情获取）"}},{"kind":"output","label":"删除结果"}],"edges":[[0,1],[1,2]]},
    {"id":"xhs_delete_all_my_comments","group":"小红书自动化","name":"全量删除我的所有评论（零输入）","desc":"删除当前登录账号自己的所有评论，无需填 feed_id 或令牌：自动从通知「评论和@」反推我评论过的笔记并逐篇删。注意：网页端没有『我的评论』全量列表，只有被回复过、能反推到的笔记会被处理；从未出现在通知里的评论覆盖不到；点节点『✎ 点击编辑属性』可改 concurrency（并发页签数，默认 5，可配 1~10，填 1 顺序删）；收尾会复核是否删净，未删净自动补跑一次并明确报错，不会静默结束","input":"点运行即删除我评论过的所有笔记下、我自己的评论（谨慎：不可恢复）","nodes":[{"kind":"input","label":"运行说明（无需填参数）","value":"点运行即删除我评论过的所有笔记下、我自己的评论"},{"kind":"tool","ref":"xhs_delete_all_my_comments","label":"全量删除我的评论","params":{"max_feeds":"50","max_rounds_per_feed":"8","concurrency":"5"}},{"kind":"output","label":"删除汇总与逐篇明细"}],"edges":[[0,1],[1,2]]},
    {"id":"xhs_delete_my_comments_loop","group":"小红书自动化","name":"循环删除某篇笔记里我的评论（需填 feed_id）","desc":"按单篇笔记边查边删：入口填 feed_id，节点参数里替换 xsec_token，只删当前账号在这篇笔记下的一级/楼中楼评论。想全量删除请改用『全量删除我的所有评论（零输入）』模板","input":"填笔记 feed_id（从搜索结果复制），并在节点参数里替换 xsec_token","nodes":[{"kind":"input","label":"笔记 feed_id","value":"填笔记 feed_id（从搜索结果复制）"},{"kind":"tool","ref":"xhs_delete_my_comments","label":"边查边删我的评论","params":{"feed_id":"${input.text}","xsec_token":"从搜索结果复制 xsec_token","max_rounds":"8"}},{"kind":"output","label":"删除汇总与明细"}],"edges":[[0,1],[1,2]]}
  ];

  function fgPresetById(id) {
    for (var i = 0; i < FG_PRESETS.length; i++) if (FG_PRESETS[i].id === id) return FG_PRESETS[i];
    return null;
  }
  /** 按数组首次出现顺序收成 [{key,label,items}]，模板树与弹窗共用同一份分组。 */
  function fgPresetGroups() {
    var out = [], by = {};
    FG_PRESETS.forEach(function (p) {
      if (!by[p.group]) {
        by[p.group] = { key: 'preset_' + out.length, label: p.group, items: [] };
        out.push(by[p.group]);
      }
      by[p.group].items.push(p);
    });
    return out;
  }
  function fgPresetToolNames(p) {
    return (p.nodes || []).filter(function (n) { return n.kind === 'tool' || n.kind === 'llm' || n.kind === 'condition'; })
      .map(function (n) { return n.kind === 'llm' ? 'llm.chat' : n.kind === 'condition' ? 'condition.check' : n.ref; });
  }
  function fgPresetUid() {
    return 'nd_' + Date.now().toString(36) + Math.random().toString(36).slice(2, 6);
  }
  /** 模板 → 运行时图：把 edges 的下标换成新生成的节点 id，并排好不重叠的坐标。
      不复用 fgUid 是为了让本片不依赖 17 的定义顺序（两片同 IIFE，函数提升虽可用，解耦更稳）。 */
  function fgPresetGraph(p) {
    var ids = [];
    var nodes = (p.nodes || []).map(function (s, i) {
      var n = {
        id: fgPresetUid() + '_' + i, kind: s.kind,
        x: 40 + (i % 4) * 210, y: 60 + Math.floor(i / 4) * 130 + (i % 2) * 18,
        label: s.label || (s.kind === 'input' ? '输入' : s.kind === 'output' ? '输出' : s.ref)
      };
      if (s.kind === 'input') n.value = s.value != null ? s.value : (p.input || '');
      if (s.kind === 'tool' || s.kind === 'func') { n.ref = s.ref; n.params = s.params || {}; }
      if (s.kind === 'llm') {
        n.role = s.ref || 'assistant'; n.system = s.system || ''; n.prompt = s.prompt || '';
        n.modelId = s.modelId || ''; n.temperature = s.temperature != null ? s.temperature : '';
        n.maxTokens = s.maxTokens != null ? s.maxTokens : '';
        if (!n.system || !n.prompt) {
          var d = fgLlmDefaults(n.role);
          n.system = n.system || d.system; n.prompt = n.prompt || d.prompt;
        }
      }
      if (s.kind === 'condition') {
        n.field = s.field || ''; n.op = s.op || 'contains'; n.value = s.value != null ? s.value : '';
      }
      ids.push(n.id);
      return n;
    });
    // 条件格的第一条出边＝「是」，第二条及以后＝「否」。模板数据仍用纯下标数组，
    // Go 侧静态围栏只认端点，分支是在生成运行时图时补的。
    var branchSeen = {};
    var edges = (p.edges || []).map(function (e) {
      var edge = { from: ids[e[0]], to: ids[e[1]] }, src = nodes[e[0]];
      if (src && src.kind === 'condition') {
        branchSeen[e[0]] = branchSeen[e[0]] || 0;
        edge.branch = branchSeen[e[0]]++ === 0 ? 'true' : 'false';
      }
      return edge;
    });
    return { nodes: nodes, edges: edges };
  }
