-- 开发模式默认测试种子数据（仅在 -mode=dev 启动重建 dev.db 时执行）
-- 预置账号哈希按 salt$sha256(salt:password) 预计算：
-- admin    / Admin123!
-- student1 / Student123!
INSERT INTO users (username, password_hash, role) VALUES
    ('admin',    'devsalt$74c06f70279ecb7de70461a843f41e0ab9b1140a4d65d16502427ca707a90bad', 'admin'),
    ('student1', 'devsalt$a6c200862134aa719cbe7782ab96cb57b28508e2018629cbc7ec334f1d00e87d', 'student');

INSERT INTO subjects (name, description) VALUES
    ('软件工程',   '软件生命周期、需求分析、设计模式、体系结构与软件测试核心客观题'),
    ('数据库系统', '关系代数、第三范式 3NF、事务 ACID 与 SQLite/SQL 约束核心客观题'),
    ('计算机网络', 'OSI 七层模型、TCP/UDP、HTTP 语义与网络安全基础客观题');

INSERT INTO questions (subject_id, q_type, stem, option_a, option_b, option_c, option_d, correct_answer, explanation, status) VALUES
    (1, 'SINGLE', '以下哪种设计模式最适合根据题型动态切换判分算法，同时遵循开闭原则？', '单例模式', '策略模式', '建造者模式', '原型模式', 'B', '策略模式将不同题型的判分算法封装为可互换的策略对象，新增题型无需修改既有判分主流程。', 'PUBLISHED'),
    (1, 'SINGLE', '在软件工程生命周期中，用于确定软件“做什么”而不是“怎么做”的阶段是？', '概要设计阶段', '需求分析阶段', '编码实现阶段', '回归测试阶段', 'B', '需求分析明确软件产品的功能需求、性能指标与交互边界，设计阶段才解决“如何实现”。', 'PUBLISHED'),
    (1, 'MULTI',  '下列属于 HTTP PRG（Post-Redirect-Get）模式核心工程价值的有？', '彻底消除页面刷新导致的表单重复提交', '结合 303 状态码将 POST 响应转为幂等 GET 查看', '使服务端无需开启 HTTPS 加密传输', '降低 F5 刷新重复写入脏流水的风险', 'ABD', 'PRG 模式通过 303 重定向防止浏览器 F5 刷新重发 POST 表单，但本身不替代传输层加密。', 'PUBLISHED'),
    (1, 'JUDGE',  '在团队或课程设计开发中，应当为已发布的题目配置软下架状态（ARCHIVED），而非直接物理删除，以防止历史作答外键失效。', '正确', '错误', '', '', 'A', '软下架既能让题目停止接受新提交，又能完整保护历史作答流水与个人错题本的参照完整性。', 'PUBLISHED'),

    (2, 'SINGLE', '关系模式若已满足第二范式（2NF），且消除了所有非主属性对候选码的传递函数依赖，则该关系模式满足？', '第一范式（1NF）', '第三范式（3NF）', 'BCNF 范式', '第四范式（4NF）', 'B', '第三范式要求在 2NF 基础上消除非主属性对码的传递依赖。', 'PUBLISHED'),
    (2, 'SINGLE', '在 SQLite 数据库连接初始化时，为确保表间 FOREIGN KEY 约束严格生效，必须显式执行的指令是？', 'PRAGMA synchronous = OFF;', 'PRAGMA foreign_keys = ON;', 'PRAGMA locking_mode = EXCLUSIVE;', 'PRAGMA count_changes = ON;', 'B', 'SQLite 出于历史兼容性默认不全局开启外键检查，必须在会话打开后显式开启 foreign_keys。', 'PUBLISHED'),
    (2, 'MULTI',  '关于数据库事务 ACID 特性中“原子性（Atomicity）”与“隔离性（Isolation）”的说法正确的有？', '原子性保证批量导入要么全部提交成功，要么全部回滚失效', '隔离性防止并发执行时出现脏读等异常状态', '原子性指系统必须运行在分布式多节点环境中', '使用显式事务 Tx 并及时 Rollback 是实现批量原子导题的典型手段', 'ABD', '原子性关注操作的不可分割全成或全败，隔离性保障并发互不干扰，均与单机还是分布式无关。', 'PUBLISHED'),
    (2, 'JUDGE',  '将多选题选项强行拼接为单个逗号分隔字符串存入单一字段，符合第一范式（1NF）的原子性要求。', '正确', '错误', '', '', 'B', '1NF 要求每个字段不可再分，拆分为 option_a 至 option_d 四个独立原子列才满足 1NF。', 'PUBLISHED'),

    (3, 'SINGLE', 'RFC 9110 规范中，用于在响应 POST 提交表单后引导浏览器改用幂等 GET 方法请求结果页的状态码是？', '200 OK', '303 See Other', '403 Forbidden', '502 Bad Gateway', 'B', 'HTTP 303 See Other 明确指示客户端使用 GET 方法跟随 Location 重定向目标，是 PRG 模式的标准状态码。', 'PUBLISHED'),
    (3, 'SINGLE', '为防止浏览器内运行的前端脚本（XSS）通过 document.cookie 窃取服务端会话令牌，应在 Set-Cookie 中设置什么属性？', 'HttpOnly', 'Path=/admin', 'Max-Age=0', 'Domain=*', 'A', '设置 HttpOnly 后客户端 JavaScript 无法通过 document.cookie 读取该会话标识。', 'PUBLISHED'),
    (3, 'MULTI',  '在暴露供外部 AI 调用的 MCP（JSON-RPC 2.0）服务端时，合理的安全控制措施包括？', '请求头携带个人 Bearer 令牌并在库中仅存 SHA-256 哈希', '由服务端从令牌映射 user_id 并强制限定只读个人视图', '将 AI 生成的变式题单默认以 ARCHIVED 草稿状态入库等待人工审核', '允许匿名客户端免鉴权直接上架并覆盖已有公域题目', 'ABC', '严格鉴权、数据归属隔离与草稿人机协同审核是防范越权泄密与 AI 幻觉污染的核心措施。', 'PUBLISHED'),
    (3, 'JUDGE',  '仅依靠前端 HTML 属性或 JavaScript 脚本进行表单校验，无需在服务端 handler 或 service 层再次校验参数合法性。', '正确', '错误', '', '', 'B', '客户端校验仅提升交互体验，安全防线必须在服务端对请求体积、格式与权限做强校验。', 'PUBLISHED');
