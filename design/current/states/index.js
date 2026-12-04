// Generated from index.json by the design snapshot tooling.
globalThis.DESIGN_STATES = {
  "schema": "loopback.design.states/1",
  "sourceCommit": "09d01b80f07af761d22490224c2311bb1764502c",
  "now": "2026-12-03T22:01:00+08:00",
  "clients": {
    "cindy": {
      "id": "cli_cindy",
      "name": "cindy",
      "displayName": "Cindy",
      "letter": "C",
      "state": "approved",
      "online": true,
      "heldCount": 2,
      "lastSeenAt": "2026-12-03T21:56:00+08:00"
    },
    "codex": {
      "id": "cli_codex",
      "name": "codex",
      "displayName": "Codex",
      "letter": "Cx",
      "state": "approved",
      "online": true,
      "heldCount": 1,
      "lastSeenAt": "2026-12-03T21:58:00+08:00"
    },
    "claude": {
      "id": "cli_claude",
      "name": "claude-code",
      "displayName": "Claude Code",
      "letter": "CC",
      "state": "approved",
      "online": true,
      "heldCount": 0,
      "lastSeenAt": "2026-12-03T21:50:00+08:00"
    },
    "dsh": {
      "id": "cli_dsh",
      "name": "dsh",
      "displayName": "Dsh",
      "letter": "Dsh",
      "state": "approved",
      "online": true,
      "heldCount": 0,
      "lastSeenAt": "2026-12-03T21:45:00+08:00"
    },
    "ciBot": {
      "id": "cli_ci_bot",
      "name": "ci-bot",
      "displayName": "CI 机器人",
      "letter": "CI",
      "state": "pending",
      "online": null,
      "heldCount": 0,
      "lastSeenAt": null
    }
  },
  "sources": {
    "manual": {
      "id": "src_manual",
      "type": "manual",
      "displayName": "手动记录",
      "letter": "手",
      "status": "ok",
      "routable": true
    },
    "feishu": {
      "id": "src_feishu",
      "type": "feishu",
      "displayName": "飞书",
      "letter": "飞",
      "status": "ok",
      "routable": true
    },
    "ci": {
      "id": "src_cli_cli_ci_bot",
      "type": "cli",
      "displayName": "CI 机器人",
      "letter": "CI",
      "status": "paused",
      "routable": true
    }
  },
  "scenes": {
    "popover-list": {
      "subtitle": "1 件待处理",
      "laterCollapsed": true,
      "stale": false,
      "banner": null,
      "items": [
        {
          "id": "task_021",
          "state": "awaiting_review",
          "group": "need",
          "title": "入职指南已生成，等待你验收",
          "originChannel": "手动记录",
          "holder": "cindy",
          "executor": "cindy",
          "round": 1,
          "plan": [],
          "quickActions": [
            "complete",
            "snooze"
          ],
          "clickExpands": false
        },
        {
          "id": "task_022",
          "state": "pending",
          "group": "pending",
          "title": "整理上线检查清单",
          "originChannel": "飞书 · 产品群",
          "assignee": "cindy",
          "executor": "cindy",
          "round": 1,
          "eligibilityLabel": "等待 Cindy 领取",
          "quickActions": [
            "assign"
          ],
          "clickExpands": false
        },
        {
          "id": "task_023",
          "state": "in_progress",
          "group": "running",
          "title": "汇总飞书产品群的新消息",
          "originChannel": "飞书 · 产品群",
          "holder": "codex",
          "executor": "codex",
          "round": 1,
          "plan": [
            {
              "title": "读取新消息",
              "status": "done"
            },
            {
              "title": "整理成待办",
              "status": "doing"
            }
          ],
          "progressText": "正在整理第 2 条消息",
          "quickActions": [],
          "clickExpands": true,
          "expanded": false
        },
        {
          "id": "task_024",
          "state": "snoozed",
          "group": "later",
          "title": "确认微信里的报价",
          "originChannel": "微信 · 供应商群",
          "holder": "cindy",
          "executor": "cindy",
          "round": 1,
          "snoozeLabel": "1 小时后提醒 · 23:01",
          "quickActions": [
            "wake"
          ],
          "clickExpands": false
        }
      ]
    },
    "popover-detail-awaiting-review": {
      "detail": {
        "id": "task_021",
        "state": "awaiting_review",
        "title": "入职指南已生成，等待你验收",
        "statusText": "等待验收 · Cindy",
        "dot": "solid",
        "flow": [
          "done",
          "done",
          "done",
          "current"
        ],
        "agentName": "Cindy",
        "actionsEnabled": true,
        "fields": [
          {
            "type": "source",
            "label": "来源",
            "value": "飞书 · 产品群",
            "url": "https://applink.feishu.cn/client/chat/open?openChatId=oc_demo"
          },
          {
            "type": "executor",
            "label": "执行者",
            "value": "Cindy · 已完成"
          },
          {
            "type": "result",
            "label": "成果",
            "summary": "已生成入职指南，包含办公、账号和第一周安排。",
            "artifacts": [
              {
                "name": "onboarding-plan.html",
                "size": 18320,
                "missing": false
              }
            ],
            "placeholder": null
          },
          {
            "type": "round",
            "label": "轮次",
            "value": 1
          }
        ],
        "timeline": [
          {
            "at": "21:48",
            "text": "Cindy 领取任务"
          },
          {
            "at": "21:56",
            "text": "Cindy 提交成果"
          },
          {
            "at": "21:56",
            "text": "等待用户验收"
          }
        ],
        "inlineActions": [
          {
            "action": "openArtifacts",
            "label": "打开成果"
          },
          {
            "action": "resume",
            "label": "回到 Cindy"
          },
          {
            "action": "snooze",
            "label": "稍后"
          }
        ],
        "secondary": {
          "action": "reject",
          "label": "打回修改"
        },
        "primary": {
          "action": "accept",
          "label": "标记完成"
        }
      }
    },
    "popover-sheet-snooze": {
      "detail": {
        "id": "task_021",
        "state": "awaiting_review",
        "title": "入职指南已生成，等待你验收",
        "statusText": "等待验收 · Cindy",
        "dot": "solid",
        "flow": [
          "done",
          "done",
          "done",
          "current"
        ],
        "agentName": "Cindy",
        "actionsEnabled": true,
        "fields": [
          {
            "type": "source",
            "label": "来源",
            "value": "飞书 · 产品群"
          },
          {
            "type": "executor",
            "label": "执行者",
            "value": "Cindy · 已完成"
          },
          {
            "type": "result",
            "label": "成果",
            "summary": "已生成入职指南。",
            "artifacts": [],
            "placeholder": null
          }
        ],
        "timeline": [],
        "inlineActions": [
          {
            "action": "openArtifacts",
            "label": "打开成果"
          }
        ],
        "secondary": {
          "action": "reject",
          "label": "打回修改"
        },
        "primary": {
          "action": "accept",
          "label": "标记完成"
        }
      },
      "snooze": {
        "title": "稍后提醒",
        "options": [
          {
            "title": "10 分钟后",
            "time": "22:11",
            "label": "10 分钟后提醒 · 22:11"
          },
          {
            "title": "1 小时后",
            "time": "23:01",
            "label": "1 小时后提醒 · 23:01"
          },
          {
            "title": "明天",
            "time": "09:00",
            "label": "明天 09:00 提醒"
          }
        ]
      }
    },
    "settings-connectors": {
      "selectedSection": "connectors",
      "gallery": {
        "summary": "已连接 6 个",
        "connected": [
          {
            "name": "飞书",
            "letter": "飞",
            "icon": "feishu",
            "status": "connected",
            "statusTitle": "已连接",
            "detail": "最近事件 2 分钟前",
            "action": "管理"
          },
          {
            "name": "CI 机器人",
            "letter": "CI",
            "status": "paused",
            "statusTitle": "已暂停",
            "detail": "最近投递 还没有记录",
            "action": "管理"
          },
          {
            "name": "Claude Code",
            "letter": "CC",
            "clientName": "claude-code",
            "status": "connected",
            "statusTitle": "已连接",
            "detail": "最近活动 11 分钟前",
            "action": "管理"
          },
          {
            "name": "Cindy",
            "letter": "C",
            "clientName": "cindy",
            "status": "connected",
            "statusTitle": "已连接",
            "detail": "最近活动 5 分钟前",
            "action": "管理"
          },
          {
            "name": "Codex",
            "letter": "Cx",
            "clientName": "codex",
            "status": "connected",
            "statusTitle": "已连接",
            "detail": "最近活动 3 分钟前",
            "action": "管理"
          },
          {
            "name": "Dsh",
            "letter": "Dsh",
            "clientName": "dsh",
            "status": "connected",
            "statusTitle": "已连接",
            "detail": "最近活动 15 分钟前",
            "action": "管理"
          }
        ],
        "available": [],
        "comingSoon": [
          {
            "name": "微信",
            "letter": "微",
            "description": "把聊天和群里的消息转成事项",
            "action": "unavailable"
          },
          {
            "name": "Slack",
            "letter": "S",
            "description": "把 @ 和关键词消息转成事项",
            "action": "unavailable"
          },
          {
            "name": "钉钉",
            "letter": "钉",
            "description": "接收群聊和待办提醒",
            "action": "unavailable"
          },
          {
            "name": "邮件",
            "letter": "邮",
            "description": "读取需要回复的邮件",
            "action": "unavailable"
          },
          {
            "name": "提醒事项",
            "letter": "提",
            "description": "同步系统提醒事项",
            "action": "unavailable"
          }
        ]
      }
    },
    "settings-agents": {
      "selectedSection": "agents",
      "pendingApprovals": [
        {
          "name": "ci-bot",
          "kindLabel": "命令行来源",
          "metaLine": "命令行来源 · ci-bot · 首次出现 昨天 16:00",
          "similarHint": null
        }
      ],
      "routeSources": [
        {
          "id": "src_manual",
          "name": "手动记录",
          "letter": "手",
          "type": "manual"
        },
        {
          "id": "src_feishu",
          "name": "飞书",
          "letter": "飞",
          "type": "feishu"
        }
      ],
      "routeAgents": [
        {
          "id": "cli_cindy",
          "clientName": "cindy",
          "name": "Cindy",
          "letter": "C",
          "online": true,
          "statusLine": "处理中 · 2 件事项 · 最近活动 5 分钟前"
        },
        {
          "id": "cli_codex",
          "clientName": "codex",
          "name": "Codex",
          "letter": "Cx",
          "online": true,
          "statusLine": "空闲 · 最近活动 3 分钟前"
        },
        {
          "id": "cli_claude",
          "clientName": "claude-code",
          "name": "Claude Code",
          "letter": "CC",
          "online": true,
          "statusLine": "空闲 · 最近活动 11 分钟前"
        },
        {
          "id": "cli_dsh",
          "clientName": "dsh",
          "name": "Dsh",
          "letter": "Dsh",
          "online": true,
          "statusLine": "空闲 · 最近活动 15 分钟前"
        }
      ],
      "routes": [
        {
          "sourceId": "src_manual",
          "clientId": "cli_cindy"
        },
        {
          "sourceId": "src_feishu",
          "clientId": "cli_cindy"
        }
      ],
      "selectedSourceId": null,
      "selectedAgentId": "cli_cindy",
      "selectedEndpoint": null,
      "testHighlight": null,
      "service": {
        "available": true,
        "accepting": true,
        "statusText": "运行中",
        "subtitle": null
      },
      "skill": {
        "title": "回环任务",
        "subtitle": "让智能体领取、汇报和提交任务；完成后只会进入「等待验收」",
        "cliPath": "~/.local/bin/loopbackctl",
        "trustBoundary": "信任边界是这台 Mac 上的同一个 macOS 用户。"
      }
    },
    "settings-notifications": {
      "selectedSection": "notifications",
      "notificationAuthorization": "authorized",
      "events": [
        {
          "title": "任务完成需要验收时通知",
          "isOn": true,
          "enabled": true,
          "subtitle": null
        },
        {
          "title": "Agent 需要补充信息时通知",
          "isOn": true,
          "enabled": true,
          "subtitle": null
        },
        {
          "title": "执行失败或阻塞时通知",
          "isOn": true,
          "enabled": true,
          "subtitle": null
        },
        {
          "title": "等待的人回复时通知",
          "isOn": false,
          "enabled": false,
          "subtitle": "当前版本暂不支持自动检测对方回复"
        },
        {
          "title": "稍后提醒到期时通知",
          "isOn": true,
          "enabled": true,
          "subtitle": null
        }
      ],
      "schedule": [
        {
          "title": "免打扰时间",
          "isOn": true,
          "enabled": true,
          "subtitle": "免打扰期间，事项仍会记录，只是不弹出通知",
          "control": "dndTimes",
          "from": "22:00",
          "to": "08:00"
        },
        {
          "title": "合并完成摘要",
          "isOn": false,
          "enabled": true,
          "subtitle": "把多个完成通知合并成一条",
          "control": "none"
        },
        {
          "title": "已完成 24 小时但未验收时再次提醒",
          "isOn": true,
          "enabled": true,
          "subtitle": null,
          "control": "none"
        }
      ]
    },
    "popover-list-executor-offline": {
      "subtitle": "1 个执行中",
      "laterCollapsed": true,
      "stale": false,
      "banner": null,
      "items": [
        {
          "id": "task_031",
          "state": "in_progress",
          "group": "running",
          "title": "核对上线检查清单",
          "originChannel": "飞书 · 产品群",
          "holder": "cindy",
          "executor": "cindy",
          "holderOffline": true,
          "round": 2,
          "plan": [
            {
              "title": "收集检查项",
              "status": "done"
            },
            {
              "title": "核对负责人",
              "status": "doing"
            },
            {
              "title": "输出清单",
              "status": "todo"
            }
          ],
          "progressText": "正在核对第 2 项",
          "quickActions": [],
          "clickExpands": true,
          "expanded": true
        },
        {
          "id": "task_032",
          "state": "pending",
          "group": "pending",
          "title": "整理回滚步骤",
          "originChannel": "飞书 · 产品群",
          "assignee": "cindy",
          "executor": "cindy",
          "round": 2,
          "eligibilityLabel": "等待 Cindy 返工",
          "quickActions": [
            "assign"
          ],
          "clickExpands": false
        },
        {
          "id": "task_033",
          "state": "snoozed",
          "group": "later",
          "title": "确认微信里的报价",
          "originChannel": "微信 · 供应商群",
          "holder": "cindy",
          "executor": "cindy",
          "round": 1,
          "snoozeLabel": "1 小时后提醒 · 23:01",
          "quickActions": [
            "wake"
          ],
          "clickExpands": false
        }
      ]
    },
    "popover-detail-rework": {
      "detail": {
        "id": "task_032",
        "state": "pending",
        "title": "整理回滚步骤",
        "statusText": "等待 Cindy 返工（第 2 轮）",
        "dot": "hollow",
        "flow": [
          "done",
          "current",
          "empty",
          "empty"
        ],
        "agentName": "Cindy",
        "actionsEnabled": true,
        "fields": [
          {
            "type": "source",
            "label": "来源",
            "value": "飞书 · 产品群",
            "url": "https://applink.feishu.cn/client/chat/open?openChatId=oc_demo"
          },
          {
            "type": "summary",
            "label": "摘要",
            "value": "补上回滚步骤，并说明负责人。"
          },
          {
            "type": "created",
            "label": "创建",
            "value": "21:40"
          },
          {
            "type": "taskID",
            "label": "任务 ID",
            "value": "task_032"
          },
          {
            "type": "claimRule",
            "label": "领取规则",
            "value": "等待 Cindy 返工（第 2 轮），也可以改派给其他智能体。"
          },
          {
            "type": "executor",
            "label": "执行者",
            "value": "Cindy"
          },
          {
            "type": "round",
            "label": "轮次",
            "value": 2
          },
          {
            "type": "rework",
            "label": "打回意见",
            "value": "补上回滚步骤"
          },
          {
            "type": "result",
            "label": "成果",
            "summary": "已整理 12 项检查，附清单和脚本。",
            "artifacts": [
              {
                "name": "checklist.md",
                "size": 2048,
                "missing": false
              }
            ],
            "placeholder": null
          }
        ],
        "timeline": [
          {
            "at": "21:40",
            "text": "Cindy 领取任务"
          },
          {
            "at": "21:47",
            "text": "Cindy 提交成果"
          },
          {
            "at": "21:49",
            "text": "你打回修改：补上回滚步骤"
          }
        ],
        "inlineActions": [
          {
            "action": "copyClaimCommand",
            "label": "复制领取命令"
          },
          {
            "action": "dismiss",
            "label": "不需要处理"
          }
        ],
        "secondary": {
          "action": "takeOver",
          "label": "我自己处理"
        },
        "primary": {
          "action": "assign",
          "label": "指派给…"
        }
      }
    },
    "popover-detail-third-party-unassigned": {
      "detail": {
        "id": "task_034",
        "state": "pending",
        "title": "整理飞书里的报价确认",
        "statusText": "等待你指派",
        "dot": "hollow",
        "flow": [
          "done",
          "current",
          "empty",
          "empty"
        ],
        "agentName": null,
        "actionsEnabled": true,
        "originTrust": "third_party",
        "assignee": null,
        "routes": [],
        "eligibilityLabel": "等待你指派",
        "fields": [
          {
            "type": "source",
            "label": "来源",
            "value": "飞书 · 供应商群",
            "url": "https://applink.feishu.cn/client/chat/open?openChatId=oc_supplier"
          },
          {
            "type": "summary",
            "label": "摘要",
            "value": "供应商发来报价，需要确认是否接受。"
          },
          {
            "type": "created",
            "label": "创建",
            "value": "21:58"
          },
          {
            "type": "taskID",
            "label": "任务 ID",
            "value": "task_034"
          },
          {
            "type": "claimRule",
            "label": "领取规则",
            "value": "这条来自第三方，需要你指派后才会交给智能体。"
          },
          {
            "type": "executor",
            "label": "执行者",
            "value": "尚未指派"
          }
        ],
        "timeline": [
          {
            "at": "21:58",
            "text": "收到飞书消息"
          },
          {
            "at": "21:58",
            "text": "等待你指派"
          }
        ],
        "inlineActions": [
          {
            "action": "copyClaimCommand",
            "label": "复制领取命令"
          },
          {
            "action": "dismiss",
            "label": "不需要处理"
          }
        ],
        "secondary": {
          "action": "takeOver",
          "label": "我自己处理"
        },
        "primary": {
          "action": "assign",
          "label": "指派给…"
        }
      }
    },
    "popover-detail-artifact-missing": {
      "detail": {
        "id": "task_035",
        "state": "awaiting_review",
        "title": "上线检查清单，等待你验收",
        "statusText": "等待验收 · Cindy",
        "dot": "solid",
        "flow": [
          "done",
          "done",
          "done",
          "current"
        ],
        "agentName": "Cindy",
        "actionsEnabled": true,
        "fields": [
          {
            "type": "source",
            "label": "来源",
            "value": "手动记录"
          },
          {
            "type": "executor",
            "label": "执行者",
            "value": "Cindy · 已完成"
          },
          {
            "type": "result",
            "label": "成果",
            "summary": "已整理 12 项检查，附清单和脚本。",
            "artifacts": [
              {
                "name": "checklist.md",
                "size": 2048,
                "missing": true
              }
            ],
            "placeholder": null,
            "missingMessage": "成果文件缺失，无法打开"
          }
        ],
        "timeline": [
          {
            "at": "21:47",
            "text": "Cindy 提交成果"
          },
          {
            "at": "21:47",
            "text": "等待用户验收"
          }
        ],
        "inlineActions": [
          {
            "action": "openArtifacts",
            "label": "打开成果",
            "disabled": true,
            "disabledReason": "成果文件缺失"
          },
          {
            "action": "snooze",
            "label": "稍后"
          }
        ],
        "secondary": {
          "action": "reject",
          "label": "打回修改"
        },
        "primary": {
          "action": "accept",
          "label": "标记完成"
        }
      }
    },
    "popover-list-connection-not-running": {
      "subtitle": "1 件待处理",
      "laterCollapsed": true,
      "stale": true,
      "connection": {
        "state": "notRunning",
        "banner": {
          "title": "本地任务服务未运行",
          "primary": {
            "label": "启动服务"
          }
        }
      },
      "items": [
        {
          "id": "task_021",
          "state": "awaiting_review",
          "group": "need",
          "title": "入职指南已生成，等待你验收",
          "originChannel": "手动记录",
          "holder": "cindy",
          "executor": "cindy",
          "round": 1,
          "plan": [],
          "quickActions": [
            "complete",
            "snooze"
          ],
          "clickExpands": false
        },
        {
          "id": "task_022",
          "state": "pending",
          "group": "pending",
          "title": "整理上线检查清单",
          "originChannel": "飞书 · 产品群",
          "assignee": "cindy",
          "executor": "cindy",
          "round": 1,
          "eligibilityLabel": "等待 Cindy 领取",
          "quickActions": [
            "assign"
          ],
          "clickExpands": false
        }
      ]
    },
    "settings-agents-routing": {
      "selectedSection": "agents",
      "pendingApprovals": [],
      "routeSources": [
        {
          "id": "src_manual",
          "name": "手动记录",
          "letter": "手",
          "type": "manual"
        },
        {
          "id": "src_feishu",
          "name": "飞书",
          "letter": "飞",
          "type": "feishu"
        },
        {
          "id": "src_cli_cli_ci_bot",
          "name": "CI 机器人",
          "letter": "CI",
          "type": "cli"
        }
      ],
      "routeAgents": [
        {
          "id": "cli_cindy",
          "clientName": "cindy",
          "name": "Cindy",
          "letter": "C",
          "online": true,
          "statusLine": "处理中 · 2 件事项 · 最近活动 5 分钟前"
        },
        {
          "id": "cli_codex",
          "clientName": "codex",
          "name": "Codex",
          "letter": "Cx",
          "online": true,
          "statusLine": "空闲 · 最近活动 3 分钟前"
        },
        {
          "id": "cli_claude",
          "clientName": "claude-code",
          "name": "Claude Code",
          "letter": "CC",
          "online": true,
          "statusLine": "空闲 · 最近活动 11 分钟前"
        },
        {
          "id": "cli_dsh",
          "clientName": "dsh",
          "name": "Dsh",
          "letter": "Dsh",
          "online": true,
          "statusLine": "空闲 · 最近活动 15 分钟前"
        }
      ],
      "routes": [
        {
          "sourceId": "src_manual",
          "clientId": "cli_cindy"
        },
        {
          "sourceId": "src_feishu",
          "clientId": "cli_cindy"
        },
        {
          "sourceId": "src_cli_cli_ci_bot",
          "clientId": "cli_codex"
        }
      ],
      "selectedSourceId": "src_feishu",
      "selectedAgentId": "cli_cindy",
      "selectedEndpoint": "source:src_feishu",
      "testHighlight": {
        "sourceId": "src_feishu",
        "clientIds": [
          "cli_cindy"
        ],
        "active": true
      },
      "service": {
        "available": true,
        "accepting": true,
        "statusText": "运行中",
        "subtitle": null
      },
      "skill": {
        "title": "回环任务",
        "subtitle": "让智能体领取、汇报和提交任务；完成后只会进入「等待验收」",
        "cliPath": "~/.local/bin/loopbackctl",
        "trustBoundary": "信任边界是这台 Mac 上的同一个 macOS 用户。"
      }
    }
  }
};
if (typeof module === "object" && module.exports) module.exports = globalThis.DESIGN_STATES;
