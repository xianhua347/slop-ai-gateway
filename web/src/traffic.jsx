import React, { useState, useEffect } from "react";
import {
  Alert,
  Button,
  Card,
  Empty,
  Input,
  Pagination,
  Segmented,
  Select,
  Spin,
  Table,
  Tag,
  Tooltip,
} from "antd";
import {
  ApiOutlined,
  ArrowRightOutlined,
  CheckCircleOutlined,
  DollarOutlined,
  ThunderboltOutlined,
} from "@ant-design/icons";
import { api, columns, money, names, number, timestamp } from "./api";
function useRead(path, epoch) {
  const [result, setResult] = useState({});
  useEffect(() => {
    const c = new AbortController();
    setResult({});
    api(path, "GET", undefined, c.signal)
      .then((data) => setResult({ data }))
      .catch((e) => {
        if (!c.signal.aborted) setResult({ error: e.message });
      });
    return () => c.abort();
  }, [path, epoch]);
  return result;
}
const statusNames = { ok: "成功", limited: "超出配额", error: "失败" };
const logColumns = columns([
  ["时间", "Time", timestamp],
  ["模型", "Model", (v) => <code>{v}</code>],
  ["租户", "Tenant"],
  [
    "状态",
    "Status",
    (s) => (
      <Tag
        bordered={false}
        color={{ ok: "green", limited: "gold", error: "red" }[s]}
      >
        {statusNames[s]}
      </Tag>
    ),
  ],
  ["Token", "Input", (v, r) => number(v + r.Output)],
  ["耗时", "Latency", (v) => v + " ms"],
]);
function LogTable({ rows, details = false }) {
  return (
    <Table
      rowKey="ID"
      size="middle"
      columns={logColumns}
      scroll={{ x: 580 }}
      pagination={false}
      dataSource={rows}
      locale={{
        emptyText: (
          <Empty
            image={Empty.PRESENTED_IMAGE_SIMPLE}
            description="暂无模型调用"
          />
        ),
      }}
      expandable={
        details
          ? {
              expandedRowRender: (r) => (
                <div className="log-detail">
                  <span>
                    请求 ID <code>{r.Request}</code>
                  </span>
                  <span>
                    Agent <b>{r.Agent || "—"}</b>
                  </span>
                  <span>
                    输入 / 输出{" "}
                    <b>
                      {r.Input} / {r.Output}
                    </b>
                  </span>
                  <span>
                    估算成本 <b>{money(r.Cost)}</b>
                  </span>
                  <span>
                    缓存 <b>{r.Cached ? "命中" : "未命中"}</b>
                  </span>
                </div>
              ),
            }
          : undefined
      }
    />
  );
}
function Feed({ result, children }) {
  if (result.error) return <Alert type="error" message={result.error} />;
  return result.data ? (
    children(result.data)
  ) : (
    <div className="loading">
      <Spin />
    </div>
  );
}
export function Logs({ epoch }) {
  const [page, setPage] = useState(1),
    [q, setQ] = useState(""),
    [status, setStatus] = useState("");
  const result = useRead(
    "logs?" + new URLSearchParams({ page, q, status }),
    epoch,
  );
  return (
    <Card className="panel">
      <div className="toolbar">
        <Input.Search
          allowClear
          placeholder="搜索模型、租户或请求 ID"
          onSearch={(v) => {
            setPage(1);
            setQ(v);
          }}
          style={{ maxWidth: 330 }}
        />
        <Select
          style={{ width: 135 }}
          value={status}
          onChange={(v) => {
            setPage(1);
            setStatus(v);
          }}
          options={["", ...Object.keys(statusNames)].map((k) => ({
            value: k,
            label: statusNames[k] || "全部状态",
          }))}
        />
      </div>
      <Feed result={result}>
        {(data) => (
          <>
            <LogTable rows={data.Rows} details />
            <Pagination
              current={page}
              total={data.Total}
              pageSize={20}
              showSizeChanger={false}
              onChange={setPage}
              showTotal={(v) => "共 " + v + " 条"}
              style={{ marginTop: 18 }}
            />
          </>
        )}
      </Feed>
    </Card>
  );
}
export function Overview({ cfg, epoch }) {
  const [range, setRange] = useState("24h"),
    [metric, setMetric] = useState("Calls");
  const stats = useRead("overview?range=" + range, epoch),
    logs = useRead("logs", epoch);
  return (
    <>
      <div className="range">
        <div className="subtitle">模型调用、用量与服务状态</div>
        <Segmented
          options={[
            { label: "近 24 小时", value: "24h" },
            { label: "近 7 天", value: "7d" },
          ]}
          value={range}
          onChange={setRange}
        />
      </div>
      <Feed result={stats}>
        {({ Totals: t, Series: s }) => (
          <>
            <div className="kpis">
              {[
                [ApiOutlined, "模型调用", number(t.Calls), "blue"],
                [ThunderboltOutlined, "Token 用量", number(t.Tokens), "purple"],
                [DollarOutlined, "估算成本", money(t.Cost), "amber"],
                [
                  CheckCircleOutlined,
                  "调用成功率",
                  t.Calls
                    ? ((100 * t.Success) / t.Calls).toFixed(1) + "%"
                    : "—",
                  "teal",
                ],
              ].map(([I, k, v, color]) => (
                <div className="kpi" key={k}>
                  <div>
                    <span>{k}</span>
                    <I className={"metric-icon " + color} />
                  </div>
                  <strong>{v}</strong>
                </div>
              ))}
            </div>
            <div className="overview-grid">
              <Card
                className="panel chart-card"
                title="流量趋势"
                extra={
                  <Select
                    variant="borderless"
                    value={metric}
                    onChange={setMetric}
                    options={[
                      { label: "请求数", value: "Calls" },
                      { label: "Token 数", value: "Tokens" },
                    ]}
                  />
                }
              >
                <div className="chart">
                  <div className="axis">
                    {[1, 0.75, 0.5, 0.25, 0].map((x) => (
                      <small key={x}>
                        {number(
                          Math.round(
                            x * Math.max(4, ...s.map((b) => b[metric])),
                          ),
                        )}
                      </small>
                    ))}
                  </div>
                  <div className="plot">
                    {s.map((b) => (
                      <Tooltip
                        key={b.Time}
                        title={timestamp(b.Time) + " · " + number(b[metric])}
                      >
                        <div className="bar-slot">
                          <i
                            style={{
                              height:
                                (100 * b[metric]) /
                                  Math.max(4, ...s.map((v) => v[metric])) +
                                "%",
                            }}
                          />
                        </div>
                      </Tooltip>
                    ))}
                    {!t.Calls && (
                      <div className="chart-empty">当前时段暂无调用</div>
                    )}
                  </div>
                </div>
                <div className="ticks">
                  {[s[0], s[Math.floor(s.length / 2)], s.at(-1)].map((b) => (
                    <span key={b.Time}>
                      {new Date(b.Time * 1000).toLocaleString(
                        "zh-CN",
                        range === "7d"
                          ? { month: "numeric", day: "numeric" }
                          : {
                              hour: "2-digit",
                              minute: "2-digit",
                              hour12: false,
                            },
                      )}
                    </span>
                  ))}
                </div>
                <div className="chart-footer">
                  <span>
                    平均耗时 <b>{Math.round(t.Latency)} ms</b>
                  </span>
                  <span>
                    缓存命中 <b>{number(t.Hits)}</b>
                  </span>
                </div>
              </Card>
              <Card
                title="供应商接入"
                className="panel provider-summary"
                extra={
                  <a href="#providers" aria-label="管理供应商">
                    <ArrowRightOutlined />
                  </a>
                }
              >
                {Object.entries(cfg.Providers).map(([key, p]) => (
                  <div className="provider-row" key={key}>
                    <span className={"monogram " + key}>
                      {names[key].slice(0, 1)}
                    </span>
                    <b>{names[key]}</b>
                    <small>
                      <i
                        className={
                          p.Disabled ? "off" : p.Configured ? "on" : ""
                        }
                      />
                      {p.Disabled
                        ? "已停用"
                        : p.Configured
                          ? "已配置"
                          : "待配置"}
                    </small>
                  </div>
                ))}
              </Card>
            </div>
          </>
        )}
      </Feed>
      <Card
        className="panel"
        title="最近调用"
        extra={
          <a href="#logs">
            全部日志 <ArrowRightOutlined />
          </a>
        }
      >
        <Feed result={logs}>
          {(data) => <LogTable rows={data.Rows.slice(0, 5)} />}
        </Feed>
      </Card>
    </>
  );
}
