import React, { useState } from "react";
import {
  Alert,
  App,
  Button,
  Card,
  Form,
  Input,
  InputNumber,
  Modal,
  Popconfirm,
  Select,
  Space,
  Switch,
  Table,
  Tag,
  Typography,
} from "antd";
import {
  ArrowDownOutlined,
  ArrowUpOutlined,
  DeleteOutlined,
  EditOutlined,
  KeyOutlined,
  PlusOutlined,
} from "@ant-design/icons";
import { api, columns, names, number, timestamp } from "./api";
const required = [{ required: true, message: "请填写此项" }];
const labels = {
  providers: "供应商凭证",
  routes: "模型路由",
  tenants: "租户策略",
  keys: "虚拟密钥",
  agents: "Agent 节点",
};
const info = {
  providers: "配置各协议的上游访问凭证，控制供应商是否参与路由。",
  routes: "将稳定的业务别名映射到具体供应商与模型。",
  tenants: "按租户控制模型访问、Token 速率、预算与 Agent 权限。",
  keys: "为业务应用签发租户密钥，撤销后将立即停止接受新请求。",
  cache: "按租户复用相同的非流式文本请求，减少上游调用。",
  agents: "按顺序运行各个 Agent，并将前一节点的结果交给下一节点。",
};
function Field({ name, label, children, needed = false, ...rest }) {
  return (
    <Form.Item
      name={name}
      label={label}
      rules={needed ? required : []}
      {...rest}
    >
      {children || <Input />}
    </Form.Item>
  );
}
export function Management({ page, cfg, refresh }) {
  const { message } = App.useApp(),
    [form] = Form.useForm(),
    [editing, setEditing] = useState(null),
    [busy, setBusy] = useState(false),
    [failure, setFailure] = useState(""),
    [issued, setIssued] = useState("");
  const agents = cfg.Agents || [],
    tenants = cfg.Tenants || {};
  async function change(Kind, ID, Value, Remove = false) {
    await api("config", "POST", {
      Revision: cfg.Revision,
      Kind,
      ID,
      Value,
      Remove,
    });
    await refresh();
  }
  async function run(fn) {
    try {
      await fn();
      message.success("已更新");
    } catch (e) {
      message.error(e.message);
    }
  }
  function open(row = {}) {
    setFailure("");
    setEditing(row);
    form.resetFields();
    form.setFieldsValue({ ...row });
  }
  async function save() {
    let v;
    try {
      v = await form.validateFields();
    } catch {
      return;
    }
    setBusy(true);
    setFailure("");
    try {
      if (page === "providers") {
        await change("provider", editing.ID, {
          Key: v.Key || "",
          ClearKey: !!v.ClearKey,
          Disabled: !v.Enabled,
        });
      } else if (page === "routes") {
        await change("alias", v.ID, v.Target);
      } else if (page === "tenants") {
        await change("tenant", v.ID, v);
      } else if (page === "keys") {
        const data = await api("keys", "POST", {
          Tenant: v.Tenant,
          Name: v.Name,
        });
        setIssued(data.Key);
        await refresh();
      } else if (page === "agents") {
        let next = [...agents];
        const spec = {
          Name: v.Name,
          Model: v.Model,
          Instructions: v.Instructions || "",
          MaxSteps: v.MaxSteps || 1,
          MCPServers: v.MCPServers || [],
        };
        if (editing.index === undefined) next.push(spec);
        else next[editing.index] = spec;
        await change("agents", "", next);
      }
      setEditing(null);
      message.success("已保存");
    } catch (e) {
      setFailure(e.message);
    } finally {
      setBusy(false);
    }
  }
  const editButton = (row) => (
    <Button type="link" icon={<EditOutlined />} onClick={() => open(row)}>
      编辑
    </Button>
  );
  const remove = (label, fn) => (
    <Popconfirm
      title={label}
      okText="确认"
      cancelText="取消"
      onConfirm={() => run(fn)}
    >
      <Button type="text" danger icon={<DeleteOutlined />} aria-label={label} />
    </Popconfirm>
  );
  let rows = [],
    cols = [];
  if (page === "providers") {
    rows = Object.entries(cfg.Providers).map(([ID, p]) => ({
      ID,
      ...p,
      Enabled: !p.Disabled,
    }));
    cols = columns([
      ["供应商", "ID", (id) => <b>{names[id]}</b>],
      ["协议路由", "ID", (v) => <code>{v}/</code>],
      [
        "凭证",
        "Configured",
        (v) => (
          <Tag color={v ? "green" : "default"}>{v ? "已配置" : "待配置"}</Tag>
        ),
      ],
      ["运行状态", "Enabled", (v) => (v ? "已启用" : "已停用")],
      ["操作", "ID", (_, r) => editButton(r)],
    ]);
  }
  if (page === "routes") {
    rows = Object.entries(cfg.Aliases).map(([ID, Target]) => ({ ID, Target }));
    cols = columns([
      ["模型别名", "ID", (v) => <b>{v}</b>],
      ["目标模型", "Target", (v) => <code>{v}</code>],
      [
        "操作",
        "ID",
        (_, r) => (
          <Space>
            {editButton(r)}
            {remove("删除该路由？", () => change("alias", r.ID, null, true))}
          </Space>
        ),
      ],
    ]);
  }
  if (page === "tenants") {
    rows = Object.entries(tenants).map(([ID, t]) => ({
      ID,
      ...t,
      Spend: cfg.Spend?.[ID] || 0,
    }));
    cols = columns([
      ["租户", "ID", (v) => <b>{v}</b>],
      [
        "允许的模型",
        "Models",
        (v) => (v?.length ? v.map((m) => <Tag key={m}>{m}</Tag>) : "无"),
      ],
      ["Token / 分钟", "TokensPerMinute", (v) => (v ? number(v) : "不限")],
      ["已使用（USD）", "Spend", (v) => "$" + v.toFixed(4)],
      ["预算（USD）", "BudgetUSD", (v) => (v ? "$" + v : "不限")],
      ["Agent 权限", "AllowAgentRuns", (v) => (v ? "允许" : "关闭")],
      ["操作", "ID", (_, r) => editButton(r)],
    ]);
  }
  if (page === "keys") {
    rows = cfg.Keys;
    cols = columns([
      ["名称", "Name", (v) => <b>{v}</b>],
      ["密钥 ID", "ID", (v) => <code>{v}</code>],
      ["所属租户", "Tenant"],
      ["签发时间", "Created", timestamp],
      [
        "操作",
        "ID",
        (id) =>
          remove("撤销这枚密钥？", async () => {
            await api("keys/" + id, "DELETE");
            await refresh();
          }),
      ],
    ]);
  }
  function move(index, offset) {
    const next = [...agents];
    [next[index], next[index + offset]] = [next[index + offset], next[index]];
    run(() => change("agents", "", next));
  }
  if (page === "agents") {
    rows = agents.map((a, index) => ({ ...a, index }));
    cols = columns([
      [
        "执行顺序",
        "index",
        (i) => (
          <Space>
            {i + 1}
            <Button
              size="small"
              icon={<ArrowUpOutlined />}
              disabled={!i}
              aria-label="前移"
              onClick={() => move(i, -1)}
            />
            <Button
              size="small"
              icon={<ArrowDownOutlined />}
              disabled={i === rows.length - 1}
              aria-label="后移"
              onClick={() => move(i, 1)}
            />
          </Space>
        ),
      ],
      ["Agent", "Name", (v) => <b>{v}</b>],
      ["模型", "Model", (v) => <code>{v}</code>],
      ["最大步数", "MaxSteps", (v) => v || 1],
      [
        "操作",
        "index",
        (i, r) => (
          <Space>
            {editButton(r)}
            {remove("移除此节点？", () =>
              change(
                "agents",
                "",
                agents.filter((_, j) => j !== i),
              ),
            )}
          </Space>
        ),
      ],
    ]);
  }

  return (
    <>
      <div className="section-intro">{info[page]}</div>
      {page === "cache" ? (
        <Card title="缓存策略" className="panel narrow">
          <Form
            layout="vertical"
            key={cfg.Revision}
            initialValues={{ TTL: cfg.CacheSeconds }}
            onFinish={({ TTL }) => run(() => change("cache", "", TTL))}
          >
            <Field
              name="TTL"
              label="缓存有效期（秒）"
              needed
              extra="0 表示关闭。包含工具、厂商专属参数或流式输出的请求跳过缓存。"
            >
              <InputNumber min={0} max={86400} precision={0} />
            </Field>
            <Space>
              <Button type="primary" htmlType="submit">
                保存策略
              </Button>
              <Popconfirm
                title="立即清空响应缓存？"
                onConfirm={() => run(() => api("cache/clear", "POST"))}
              >
                <Button>清空缓存</Button>
              </Popconfirm>
            </Space>
          </Form>
        </Card>
      ) : (
        <Card
          className="panel"
          title={labels[page] + "列表"}
          extra={
            page !== "providers" && (
              <Button
                type="primary"
                icon={<PlusOutlined />}
                onClick={() => open()}
              >
                {" "}
                {page === "keys" ? "签发密钥" : "新增" + labels[page]}
              </Button>
            )
          }
        >
          <Table
            columns={cols}
            dataSource={rows}
            scroll={{ x: 600 }}
            rowKey={page === "agents" ? "index" : "ID"}
            pagination={rows.length > 12 ? { pageSize: 12 } : false}
            locale={{
              emptyText:
                page === "keys" && !Object.keys(tenants).length ? (
                  <a href="#tenants">先创建租户，再签发密钥</a>
                ) : (
                  "暂无记录"
                ),
            }}
          />
        </Card>
      )}
      <Modal
        open={editing !== null}
        title={labels[page]}
        onCancel={() => setEditing(null)}
        onOk={save}
        confirmLoading={busy}
        destroyOnHidden
        okText="保存"
        cancelText="取消"
      >
        <Form form={form} layout="vertical" preserve={false}>
          {page === "providers" && (
            <>
              <Field name="ID" label="协议">
                <Input disabled />
              </Field>
              <Field
                name="Key"
                label="上游 API Key"
                extra="留空保留当前凭证。新凭证加密后写入 SQLite。"
              >
                <Input.Password autoComplete="new-password" />
              </Field>
              <Field
                name="ClearKey"
                label="移除数据库凭证，恢复环境变量"
                valuePropName="checked"
              >
                <Switch />
              </Field>
              <Field name="Enabled" label="启用供应商" valuePropName="checked">
                <Switch />
              </Field>
            </>
          )}
          {page === "routes" && (
            <>
              <Field name="ID" label="业务别名" needed>
                <Input disabled={!!editing?.ID} placeholder="assistant" />
              </Field>
              <Field name="Target" label="目标模型" needed>
                <Input placeholder="openai/gpt-4.1" />
              </Field>
            </>
          )}
          {page === "keys" && (
            <>
              <Field name="Name" label="密钥名称" needed />
              <Field name="Tenant" label="所属租户" needed>
                <Select
                  options={Object.keys(tenants).map((value) => ({ value }))}
                />
              </Field>
            </>
          )}
          {page === "tenants" && (
            <>
              <Field name="ID" label="租户 ID" needed>
                <Input disabled={!!editing?.ID} />
              </Field>
              <Field
                name="Models"
                label="允许的模型"
                extra="输入 provider/model 后按回车。* 允许所有模型，留空会拒绝全部模型。"
              >
                <Select
                  mode="tags"
                  options={[
                    { value: "*" },
                    ...Object.values(cfg.Aliases).map((value) => ({ value })),
                  ]}
                />
              </Field>
              <div className="form-grid">
                {[
                  ["TokensPerMinute", "每分钟 Token 限额"],
                  ["BudgetUSD", "累计预算（USD）"],
                  ["InputUSDPerMillion", "每百万输入 Token 单价"],
                  ["OutputUSDPerMillion", "每百万输出 Token 单价"],
                  ["USDPerImage", "每张图像单价"],
                ].map(([k, t]) => (
                  <Field key={k} name={k} label={t}>
                    <InputNumber min={0} placeholder="0" />
                  </Field>
                ))}
              </div>
              <p className="hint">
                预算和限额填 0 表示不限。启用预算时，请填写三项单价。
              </p>
              <Field
                name="AllowAgentRuns"
                label="允许执行 Agent 工作流"
                valuePropName="checked"
              >
                <Switch />
              </Field>
            </>
          )}
          {page === "agents" && (
            <>
              <Field name="Name" label="节点名称" needed />
              <Field name="Model" label="模型或别名" needed>
                <Input placeholder="default 或 provider/model" />
              </Field>
              <Field name="Instructions" label="系统指令">
                <Input.TextArea rows={3} />
              </Field>
              <Field name="MaxSteps" label="最大模型调用步数">
                <InputNumber min={1} max={64} precision={0} placeholder="1" />
              </Field>
              <Field
                name="MCPServers"
                label="受信任的 MCP 服务地址"
                extra="使用 Streamable HTTP 地址，按回车添加。"
              >
                <Select mode="tags" />
              </Field>
            </>
          )}
          {failure && <Alert type="error" message={failure} />}
        </Form>
      </Modal>
      <Modal
        open={!!issued}
        title={
          <>
            <KeyOutlined /> 虚拟密钥已签发
          </>
        }
        footer={
          <Button type="primary" onClick={() => setIssued("")}>
            已保存密钥
          </Button>
        }
        onCancel={() => setIssued("")}
      >
        <p>完整密钥仅在此处显示一次。</p>
        <Typography.Paragraph className="secret" copyable>
          {issued}
        </Typography.Paragraph>
      </Modal>
    </>
  );
}
