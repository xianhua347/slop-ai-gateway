import React, { useState, useEffect } from "react";
import { createRoot } from "react-dom/client";
import {
  App as AntApp,
  Button,
  ConfigProvider,
  Input,
  Form,
  Spin,
  Alert,
  Drawer,
  Tooltip,
} from "antd";
import zhCN from "antd/locale/zh_CN";
import {
  ApiOutlined,
  AppstoreOutlined,
  ApartmentOutlined,
  BranchesOutlined,
  DatabaseOutlined,
  DashboardOutlined,
  FileSearchOutlined,
  KeyOutlined,
  LogoutOutlined,
  MenuOutlined,
  ReloadOutlined,
  TeamOutlined,
  UserOutlined,
  LockOutlined,
  ArrowRightOutlined,
} from "@ant-design/icons";
import { api } from "./api";
import { Overview, Logs } from "./traffic";
import { Management } from "./management";
import "./style.css";
const pages = [
  [
    "工作空间",
    [
      ["overview", "运行概览", DashboardOutlined],
      ["logs", "调用日志", FileSearchOutlined],
    ],
  ],
  [
    "网关管理",
    [
      ["providers", "模型供应商", ApiOutlined],
      ["routes", "模型路由", BranchesOutlined],
      ["tenants", "租户与配额", TeamOutlined],
      ["keys", "虚拟密钥", KeyOutlined],
      ["cache", "响应缓存", DatabaseOutlined],
    ],
  ],
  ["Agent 框架", [["agents", "流程编排", ApartmentOutlined]]],
];
const all = pages.flatMap(([, list]) => list);
function Brand() {
  return (
    <div className="brand">
      <span className="brand-icon">
        <i />
        <i />
        <i />
      </span>
      <b>
        Slop <em>Gateway</em>
      </b>
    </div>
  );
}
function Login({ onLogin }) {
  const [error, setError] = useState(""),
    [pending, setPending] = useState(false);
  async function login({ token }) {
    setPending(true);
    setError("");
    try {
      await api("session", "POST", { Token: token });
      await onLogin();
    } catch (e) {
      setError(e.message);
    } finally {
      setPending(false);
    }
  }
  return (
    <div className="login">
      <section className="login-illustration">
        <Brand />
        <div className="network">
          <div className="wire" />
          <div className="node n1">
            <ApiOutlined />
            OpenAI
          </div>
          <div className="node n2">
            <ApiOutlined />
            Anthropic
          </div>
          <div className="node n3">
            <ApiOutlined />
            Gemini
          </div>
          <div className="node n4">
            <ApiOutlined />
            千问
          </div>
          <span className="hub">
            <ApartmentOutlined />
          </span>
        </div>
        <div>
          <h1>AI 网关管理控制台</h1>
          <p>集中管理模型路由、访问凭证与 Agent 工作流。</p>
        </div>
      </section>
      <section className="login-form">
        <div className="login-lock">
          <LockOutlined />
        </div>
        <h2>管理员登录</h2>
        <p>输入此实例的管理令牌以访问工作空间。</p>
        <Form layout="vertical" onFinish={login}>
          <Form.Item
            name="token"
            label="管理令牌"
            rules={[{ required: true, message: "请输入管理令牌" }]}
          >
            <Input.Password
              size="large"
              autoComplete="current-password"
              placeholder="输入管理令牌"
            />
          </Form.Item>
          {error && <Alert type="error" message={error} />}
          <Button
            block
            size="large"
            type="primary"
            htmlType="submit"
            loading={pending}
          >
            进入控制台 <ArrowRightOutlined />
          </Button>
        </Form>
        <small>
          首次启动时，服务会将令牌保存至数据目录下的 <code>admin.token</code>
          。已配置 GATEWAY_ADMIN_TOKEN 的实例使用该变量的值。
        </small>
      </section>
    </div>
  );
}
function Shell() {
  const { message } = AntApp.useApp();
  const [cfg, setCfg] = useState(),
    [auth, setAuth] = useState(null),
    [error, setError] = useState(""),
    [epoch, setEpoch] = useState(0),
    [drawer, setDrawer] = useState(false);
  const hash = () =>
    all.some(([k]) => k === location.hash.slice(1))
      ? location.hash.slice(1)
      : "overview";
  const [page, setPage] = useState(hash);
  async function refresh() {
    try {
      const data = await api("config");
      setCfg(data);
      setAuth(true);
      setError("");
      setEpoch((x) => x + 1);
    } catch (e) {
      if (e.status === 401) {
        setAuth(false);
      } else {
        setError(e.message);
        throw e;
      }
    }
  }
  useEffect(() => {
    refresh().catch(() => {});
    const expired = () => setAuth(false),
      navigate = () => {
        setPage(hash());
        setDrawer(false);
      };
    window.addEventListener("hashchange", navigate);
    window.addEventListener("session-expired", expired);
    return () => {
      window.removeEventListener("hashchange", navigate);
      window.removeEventListener("session-expired", expired);
    };
  }, []);
  if (auth === false) return <Login onLogin={refresh} />;
  if (!cfg)
    return (
      <div className="boot">
        {error ? (
          <Alert
            type="error"
            message={error}
            action={
              <Button onClick={() => refresh().catch(() => {})}>重试</Button>
            }
          />
        ) : (
          <Spin size="large" />
        )}
      </div>
    );
  const title = all.find(([key]) => key === page)[1];
  const group = pages.find(([, list]) => list.some(([key]) => key === page))[0];
  async function logout() {
    try {
      await api("session", "DELETE");
      setCfg(null);
      setAuth(false);
    } catch (e) {
      message.error(e.message);
    }
  }
  const nav = (
    <>
      <Brand />
      <div className="nav-scroll">
        {pages.map(([group, list]) => (
          <section key={group}>
            <div className="nav-group">{group}</div>
            {list.map(([key, label, Icon]) => (
              <a
                key={key}
                className={"nav-item " + (page === key ? "active" : "")}
                href={"#" + key}
              >
                <Icon />
                {label}
              </a>
            ))}
          </section>
        ))}
      </div>
      <div className="profile">
        <span className="avatar">
          <UserOutlined />
        </span>
        <div>
          <b>管理员</b>
          <small>本地工作空间</small>
        </div>
        <Tooltip title="退出登录">
          <Button
            type="text"
            icon={<LogoutOutlined />}
            aria-label="退出登录"
            onClick={logout}
          />
        </Tooltip>
      </div>
    </>
  );
  return (
    <div className="shell">
      <aside>{nav}</aside>
      <Drawer
        placement="left"
        width={235}
        open={drawer}
        onClose={() => setDrawer(false)}
        styles={{ body: { padding: 0 } }}
      >
        {nav}
      </Drawer>
      <main>
        <header>
          <div>
            <Button
              className="mobile-menu"
              type="text"
              icon={<MenuOutlined />}
              onClick={() => setDrawer(true)}
              aria-label="菜单"
            />
            <AppstoreOutlined /> <span>{group}</span>
            <i>/</i>
            <b>{title}</b>
          </div>
          <div>
            <span className="status-dot" />
            服务在线
          </div>
        </header>
        <article>
          <div className="page-title">
            <h1>{title}</h1>
            <Button
              icon={<ReloadOutlined />}
              onClick={() => refresh().catch((e) => message.error(e.message))}
            >
              刷新
            </Button>
          </div>
          {error && <Alert type="warning" message={error} />}
          {page === "overview" ? (
            <Overview cfg={cfg} epoch={epoch} />
          ) : page === "logs" ? (
            <Logs epoch={epoch} />
          ) : (
            <Management key={page} page={page} cfg={cfg} refresh={refresh} />
          )}
        </article>
      </main>
    </div>
  );
}
createRoot(document.getElementById("root")).render(
  <ConfigProvider
    locale={zhCN}
    theme={{
      token: {
        colorPrimary: "#335dde",
        colorText: "#192334",
        colorBorder: "#dce1e8",
        borderRadius: 8,
        fontFamily: "Inter, 'Noto Sans CJK SC', system-ui, sans-serif",
      },
      components: {
        Button: { primaryShadow: "none" },
        Table: { headerBg: "#f7f8fa", headerColor: "#627083" },
      },
    }}
  >
    <AntApp>
      <Shell />
    </AntApp>
  </ConfigProvider>,
);
