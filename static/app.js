/* ==========================================================================
   在线公开题库与个人错题刷题系统 - 渐进增强无障碍交互脚本（严格 CSP 'self'）
   注意：不依赖任何外部库，且禁用后服务端核心表单与 PRG 跳转依然 100% 可用
   ========================================================================== */
(function () {
  "use strict";

  document.addEventListener("DOMContentLoaded", function () {
    initNavMenu();
    initDismissibleAlerts();
    initAutoSubmitFilters();
    initConfirmDialog();
    initCopyButtons();
    initTabs();
    initPasswordToggles();
    initDevQuickFill();
    initPracticeUX();
    initAdminQuestionForm();
    initDropzone();
  });

  function showToast(message) {
    var region = document.getElementById("toast-region");
    if (!region || !message) return;
    var el = document.createElement("div");
    el.className = "toast";
    el.textContent = message;
    region.appendChild(el);
    window.setTimeout(function () {
      if (el.parentNode) el.parentNode.removeChild(el);
    }, 2600);
  }

  function initNavMenu() {
    var toggle = document.getElementById("nav-toggle");
    var collapse = document.getElementById("nav-collapse");
    if (!toggle || !collapse) return;
    toggle.addEventListener("click", function () {
      var expanded = toggle.getAttribute("aria-expanded") === "true";
      toggle.setAttribute("aria-expanded", expanded ? "false" : "true");
      collapse.classList.toggle("is-open", !expanded);
    });
  }

  function initDismissibleAlerts() {
    document.querySelectorAll("[data-dismiss-alert]").forEach(function (btn) {
      btn.addEventListener("click", function () {
        var box = btn.closest(".alert");
        if (box) box.remove();
      });
    });
  }

  function initAutoSubmitFilters() {
    document.querySelectorAll("select[data-auto-submit]").forEach(function (sel) {
      sel.addEventListener("change", function () {
        if (sel.form) sel.form.submit();
      });
    });
  }

  function initConfirmDialog() {
    var dialog = document.getElementById("confirm-dialog");
    var msgEl = document.getElementById("confirm-dialog-message");
    var okBtn = document.getElementById("confirm-dialog-ok");
    var cancelBtn = document.getElementById("confirm-dialog-cancel");
    if (!dialog || !msgEl || !okBtn || !cancelBtn) return;

    var pendingForm = null;
    var lastTrigger = null;

    document.querySelectorAll("form[data-confirm]").forEach(function (form) {
      form.addEventListener("submit", function (e) {
        if (form.dataset.confirmed === "1") {
          form.dataset.confirmed = "";
          return;
        }
        e.preventDefault();
        pendingForm = form;
        lastTrigger = document.activeElement;
        msgEl.textContent = form.getAttribute("data-confirm") || "确认执行此操作吗？";
        if (typeof dialog.showModal === "function") {
          dialog.showModal();
          cancelBtn.focus();
        } else if (window.confirm(msgEl.textContent)) {
          form.dataset.confirmed = "1";
          form.submit();
        }
      });
    });

    cancelBtn.addEventListener("click", function () {
      pendingForm = null;
      dialog.close();
      if (lastTrigger && typeof lastTrigger.focus === "function") lastTrigger.focus();
    });

    okBtn.addEventListener("click", function () {
      var f = pendingForm;
      pendingForm = null;
      dialog.close();
      if (f) {
        f.dataset.confirmed = "1";
        f.submit();
      }
    });
  }

  function initCopyButtons() {
    document.querySelectorAll("[data-copy-target]").forEach(function (btn) {
      btn.addEventListener("click", function () {
        var targetId = btn.getAttribute("data-copy-target");
        var targetEl = targetId ? document.getElementById(targetId) : null;
        if (!targetEl) return;
        var text = (targetEl.value !== undefined ? targetEl.value : targetEl.textContent) || "";
        var origText = btn.textContent;

        function markCopied() {
          btn.textContent = "已复制 ✓";
          showToast("已复制到剪贴板");
          window.setTimeout(function () {
            btn.textContent = origText;
          }, 1800);
        }

        if (navigator.clipboard && navigator.clipboard.writeText) {
          navigator.clipboard.writeText(text).then(markCopied).catch(function () {
            fallbackCopy(text);
            markCopied();
          });
        } else {
          fallbackCopy(text);
          markCopied();
        }
      });
    });
  }

  function fallbackCopy(text) {
    var ta = document.createElement("textarea");
    ta.value = text;
    ta.setAttribute("readonly", "");
    document.body.appendChild(ta);
    ta.select();
    try {
      document.execCommand("copy");
    } catch (_err) {
      /* ignore */
    }
    document.body.removeChild(ta);
  }

  function initTabs() {
    document.querySelectorAll("[data-tabs]").forEach(function (container) {
      var tabs = Array.prototype.slice.call(container.querySelectorAll('[role="tab"]'));
      var panels = Array.prototype.slice.call(container.querySelectorAll('[role="tabpanel"]'));
      if (tabs.length === 0) return;

      function activateTab(tab, updateHash) {
        var panelId = tab.getAttribute("aria-controls");
        tabs.forEach(function (t) {
          var active = t === tab;
          t.setAttribute("aria-selected", active ? "true" : "false");
          t.tabIndex = active ? 0 : -1;
        });
        panels.forEach(function (p) {
          p.hidden = p.id !== panelId;
        });
        if (updateHash && tab.dataset.hash) {
          history.replaceState(null, "", "#" + tab.dataset.hash);
        }
      }

      tabs.forEach(function (tab, idx) {
        tab.addEventListener("click", function () {
          activateTab(tab, true);
        });
        tab.addEventListener("keydown", function (e) {
          var nextIdx = idx;
          if (e.key === "ArrowRight") nextIdx = (idx + 1) % tabs.length;
          else if (e.key === "ArrowLeft") nextIdx = (idx - 1 + tabs.length) % tabs.length;
          else return;
          e.preventDefault();
          activateTab(tabs[nextIdx], true);
          tabs[nextIdx].focus();
        });
      });

      var hash = (window.location.hash || "").replace("#", "");
      if (hash) {
        var matched = tabs.find(function (t) { return t.dataset.hash === hash; });
        if (matched) activateTab(matched, false);
      }
    });
  }

  function initPasswordToggles() {
    document.querySelectorAll("[data-toggle-pwd]").forEach(function (btn) {
      btn.addEventListener("click", function () {
        var id = btn.getAttribute("data-toggle-pwd");
        var input = id ? document.getElementById(id) : null;
        if (!input) return;
        var showing = input.type === "text";
        input.type = showing ? "password" : "text";
        btn.setAttribute("aria-pressed", showing ? "false" : "true");
        btn.textContent = showing ? "显示" : "隐藏";
      });
    });
  }

  function initDevQuickFill() {
    document.querySelectorAll("[data-fill-user]").forEach(function (btn) {
      btn.addEventListener("click", function () {
        var u = btn.getAttribute("data-fill-user") || "";
        var p = btn.getAttribute("data-fill-pass") || "";
        var uIn = document.getElementById("login-username");
        var pIn = document.getElementById("login-password");
        if (uIn && pIn) {
          uIn.value = u;
          pIn.value = p;
          uIn.focus();
          showToast("已填入演示账号 " + u);
        }
      });
    });
  }

  function initPracticeUX() {
    var form = document.getElementById("practice-form");
    if (!form) return;

    var clientAlert = document.getElementById("practice-client-err");
    var inputs = Array.prototype.slice.call(form.querySelectorAll('input[name="answer"]'));

    function syncOptionStyles() {
      inputs.forEach(function (inp) {
        var label = inp.closest(".option-item");
        if (label) label.classList.toggle("is-selected", inp.checked);
      });
      if (clientAlert) clientAlert.hidden = true;
    }

    inputs.forEach(function (inp) {
      inp.addEventListener("change", syncOptionStyles);
    });
    syncOptionStyles();

    form.addEventListener("submit", function (e) {
      var anyChecked = inputs.some(function (inp) { return inp.checked; });
      if (!anyChecked) {
        e.preventDefault();
        if (clientAlert) {
          clientAlert.hidden = false;
          clientAlert.textContent = "请至少选择一个答案后再提交。";
        }
        if (inputs[0]) inputs[0].focus();
      }
    });

    // 若刚完成判分（PRG 重定向返回），柔和聚焦结果卡片以即时传达状态
    var resultCard = document.getElementById("submit-result-card");
    if (resultCard) {
      resultCard.focus({ preventScroll: true });
    }

    var prevLink = document.getElementById("practice-prev-link");
    var nextLink = document.getElementById("practice-next-link");

    document.addEventListener("keydown", function (e) {
      var tag = document.activeElement ? document.activeElement.tagName : "";
      if (tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT") {
        if (document.activeElement.type !== "radio" && document.activeElement.type !== "checkbox") {
          return;
        }
      }
      if (e.altKey || e.ctrlKey || e.metaKey) return;

      var key = e.key.toUpperCase();
      var letterIdxMap = { "A": 0, "1": 0, "B": 1, "2": 1, "C": 2, "3": 2, "D": 3, "4": 3 };
      if (Object.prototype.hasOwnProperty.call(letterIdxMap, key)) {
        var idx = letterIdxMap[key];
        var targetInput = inputs[idx];
        if (targetInput) {
          e.preventDefault();
          if (targetInput.type === "checkbox") {
            targetInput.checked = !targetInput.checked;
          } else {
            targetInput.checked = true;
          }
          syncOptionStyles();
        }
        return;
      }

      if (e.key === "ArrowLeft" || key === "P") {
        if (prevLink) {
          e.preventDefault();
          window.location.href = prevLink.href;
        }
      } else if (e.key === "ArrowRight" || key === "N") {
        if (nextLink) {
          e.preventDefault();
          window.location.href = nextLink.href;
        }
      } else if (e.key === "Enter" && tag !== "BUTTON" && tag !== "A") {
        if (resultCard && nextLink) {
          e.preventDefault();
          window.location.href = nextLink.href;
        } else if (inputs.some(function (i) { return i.checked; })) {
          e.preventDefault();
          form.requestSubmit ? form.requestSubmit() : form.submit();
        }
      }
    });
  }

  function initAdminQuestionForm() {
    var form = document.getElementById("admin-create-form");
    if (!form) return;

    var qTypeSelect = document.getElementById("admin-q-type");
    var optA = document.getElementById("admin-opt-a");
    var optB = document.getElementById("admin-opt-b");
    var optCWrap = document.getElementById("admin-opt-c-wrap");
    var optDWrap = document.getElementById("admin-opt-d-wrap");
    var optC = document.getElementById("admin-opt-c");
    var optD = document.getElementById("admin-opt-d");
    var ansHidden = document.getElementById("admin-correct-answer");
    var ansBoxes = Array.prototype.slice.call(form.querySelectorAll("input[data-ans-letter]"));
    var ansChipC = document.getElementById("ans-chip-C");
    var ansChipD = document.getElementById("ans-chip-D");

    if (!qTypeSelect || !ansHidden) return;

    function syncAnswerText() {
      var letters = [];
      ansBoxes.forEach(function (box) {
        if (box.checked && !box.disabled) {
          letters.push(box.getAttribute("data-ans-letter"));
        }
      });
      ansHidden.value = letters.join("");
    }

    ansBoxes.forEach(function (box) {
      box.addEventListener("change", function () {
        if (qTypeSelect.value !== "MULTI" && box.checked) {
          ansBoxes.forEach(function (other) {
            if (other !== box) other.checked = false;
          });
        }
        syncAnswerText();
      });
    });

    function adaptFieldsForType() {
      var t = qTypeSelect.value;
      var isJudge = t === "JUDGE";

      if (isJudge) {
        optA.value = "正确";
        optB.value = "错误";
        optA.readOnly = true;
        optB.readOnly = true;
        if (optCWrap) optCWrap.hidden = true;
        if (optDWrap) optDWrap.hidden = true;
        if (optC) optC.value = "";
        if (optD) optD.value = "";
        if (ansChipC) ansChipC.hidden = true;
        if (ansChipD) ansChipD.hidden = true;
      } else {
        if (optA.readOnly && optA.value === "正确") optA.value = "";
        if (optB.readOnly && optB.value === "错误") optB.value = "";
        optA.readOnly = false;
        optB.readOnly = false;
        if (optCWrap) optCWrap.hidden = false;
        if (optDWrap) optDWrap.hidden = false;
        if (ansChipC) ansChipC.hidden = false;
        if (ansChipD) ansChipD.hidden = false;
      }

      ansBoxes.forEach(function (box) {
        var l = box.getAttribute("data-ans-letter");
        box.disabled = isJudge && (l === "C" || l === "D");
        if (isJudge && (l === "C" || l === "D")) box.checked = false;
      });
      if (t !== "MULTI") {
        var firstChecked = ansBoxes.find(function (b) { return b.checked && !b.disabled; });
        ansBoxes.forEach(function (b) { b.checked = (b === firstChecked); });
      }
      syncAnswerText();
    }

    ansHidden.addEventListener("input", function () {
      var upper = (ansHidden.value || "").toUpperCase();
      ansBoxes.forEach(function (box) {
        if (!box.disabled) {
          box.checked = upper.indexOf(box.getAttribute("data-ans-letter")) !== -1;
        }
      });
    });

    qTypeSelect.addEventListener("change", adaptFieldsForType);
    adaptFieldsForType();
  }

  function initDropzone() {
    var dz = document.getElementById("json-dropzone");
    var fileInput = document.getElementById("import-json-file");
    var fileInfo = document.getElementById("import-file-info");
    if (!dz || !fileInput) return;

    function updateInfo() {
      if (!fileInfo) return;
      if (fileInput.files && fileInput.files.length > 0) {
        var f = fileInput.files[0];
        var kb = (f.size / 1024).toFixed(1);
        fileInfo.textContent = "已选择：" + f.name + "（" + kb + " KB）";
      } else {
        fileInfo.textContent = "支持拖拽或点击选择 .json 文件（≤ 2 MB / ≤ 500 题）";
      }
    }

    fileInput.addEventListener("change", updateInfo);
    ["dragenter", "dragover"].forEach(function (evt) {
      dz.addEventListener(evt, function (e) {
        e.preventDefault();
        dz.classList.add("is-dragover");
      });
    });
    ["dragleave", "drop"].forEach(function (evt) {
      dz.addEventListener(evt, function (e) {
        e.preventDefault();
        dz.classList.remove("is-dragover");
      });
    });
    dz.addEventListener("drop", function (e) {
      if (e.dataTransfer && e.dataTransfer.files && e.dataTransfer.files.length > 0) {
        fileInput.files = e.dataTransfer.files;
        updateInfo();
      }
    });
  }
})();
