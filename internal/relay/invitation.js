
(function(){
  var href = window.location.href;
  var hasCode = window.location.hash && window.location.hash.length > 1;
  var box = document.getElementById('prompt-box');
  var linkText = hasCode ? href : box.dataset.placeholder;
  if (!hasCode) {
    document.getElementById('no-code').style.display = 'block';
  }
  var selected = document.querySelector('.tab.active');
  var copyPromptBtn = document.getElementById('copy-prompt');
  var copyLinkBtn = document.getElementById('copy-link');
  var status = document.getElementById('copy-status');
  copyPromptBtn.disabled = copyLinkBtn.disabled = !hasCode;

  function render() {
    box.textContent = selected.dataset.prompt + '\n' + linkText;
  }
  async function copyText(text, btn) {
    status.textContent = '';
    try {
      await navigator.clipboard.writeText(text);
      status.textContent = btn.dataset.success;
    } catch (error) {
      status.textContent = fallback(text, btn) ? btn.dataset.success : btn.dataset.failure;
    }
  }
  function fallback(text, btn) {
    var ta = document.createElement('textarea');
    ta.value = text;
    ta.style.position = 'fixed';
    ta.style.opacity = '0';
    document.body.appendChild(ta);
    ta.select();
    try {
      return document.execCommand('copy');
    } catch (error) {
      return false;
    } finally {
      ta.remove();
      btn.focus();
    }
  }
  var tabs = document.querySelectorAll('.tab');
  for (var i = 0; i < tabs.length; i++) {
    tabs[i].addEventListener('click', function(){
      for (var j = 0; j < tabs.length; j++) {
        var active = tabs[j] === this;
        tabs[j].classList.toggle('active', active);
        tabs[j].setAttribute('aria-pressed', String(active));
      }
      selected = this;
      status.textContent = '';
      render();
    });
  }
  copyPromptBtn.addEventListener('click', function(){
    copyText(box.textContent, copyPromptBtn);
  });
  copyLinkBtn.addEventListener('click', function(){
    copyText(linkText, copyLinkBtn);
  });
  render();
})();
