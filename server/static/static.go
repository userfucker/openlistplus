package static

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/OpenListTeam/OpenList/v4/drivers/base"
	"github.com/OpenListTeam/OpenList/v4/internal/conf"
	"github.com/OpenListTeam/OpenList/v4/internal/setting"
	"github.com/OpenListTeam/OpenList/v4/pkg/utils"
	"github.com/OpenListTeam/OpenList/v4/public"
	"github.com/gin-gonic/gin"
)

type ManifestIcon struct {
	Src   string `json:"src"`
	Sizes string `json:"sizes,omitempty"`
	Type  string `json:"type,omitempty"`
}

type Manifest struct {
	Display  string         `json:"display"`
	Scope    string         `json:"scope"`
	StartURL string         `json:"start_url"`
	Name     string         `json:"name"`
	Icons    []ManifestIcon `json:"icons"`
}

var static fs.FS

func initStatic() {
	utils.Log.Debug("Initializing static file system...")
	if conf.Conf.DistDir == "" {
		dist, err := fs.Sub(public.Public, "dist")
		if err != nil {
			utils.Log.Fatalf("failed to read dist dir: %v", err)
		}
		static = dist
		utils.Log.Debug("Using embedded dist directory")
		return
	}
	static = os.DirFS(conf.Conf.DistDir)
	utils.Log.Infof("Using custom dist directory: %s", conf.Conf.DistDir)
}

func replaceStrings(content string, replacements map[string]string) string {
	for old, new := range replacements {
		content = strings.Replace(content, old, new, 1)
	}
	return content
}

func initIndex(siteConfig SiteConfig) {
	utils.Log.Debug("Initializing index.html...")
	// dist_dir is empty and cdn is not empty, and web_version is empty or beta or dev or rolling
	if conf.Conf.DistDir == "" && conf.Conf.Cdn != "" && (conf.WebVersion == "" || conf.WebVersion == "beta" || conf.WebVersion == "dev" || conf.WebVersion == "rolling") {
		utils.Log.Infof("Fetching index.html from CDN: %s/index.html...", siteConfig.Cdn)
		resp, err := base.RestyClient.R().
			SetHeader("Accept", "text/html").
			Get(fmt.Sprintf("%s/index.html", siteConfig.Cdn))
		if err != nil {
			utils.Log.Fatalf("failed to fetch index.html from CDN: %v", err)
		}
		if resp.StatusCode() != http.StatusOK {
			utils.Log.Fatalf("failed to fetch index.html from CDN, status code: %d", resp.StatusCode())
		}
		conf.RawIndexHtml = string(resp.Body())
		utils.Log.Info("Successfully fetched index.html from CDN")
	} else {
		utils.Log.Debug("Reading index.html from static files system...")
		indexFile, err := static.Open("index.html")
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				utils.Log.Fatalf("index.html not exist, you may forget to put dist of frontend to public/dist")
			}
			utils.Log.Fatalf("failed to read index.html: %v", err)
		}
		defer func() {
			_ = indexFile.Close()
		}()
		index, err := io.ReadAll(indexFile)
		if err != nil {
			utils.Log.Fatalf("failed to read dist/index.html")
		}
		conf.RawIndexHtml = string(index)
		utils.Log.Debug("Successfully read index.html from static files system")
	}
	utils.Log.Debug("Replacing placeholders in index.html...")
	// Construct the correct manifest path based on basePath
	manifestPath := "/manifest.json"
	if siteConfig.BasePath != "/" {
		manifestPath = siteConfig.BasePath + "/manifest.json"
	}
	replaceMap := map[string]string{
		"cdn: undefined":        fmt.Sprintf("cdn: '%s'", siteConfig.Cdn),
		"base_path: undefined":  fmt.Sprintf("base_path: '%s'", siteConfig.BasePath),
		`href="/manifest.json"`: fmt.Sprintf(`href="%s"`, manifestPath),
	}
	conf.RawIndexHtml = replaceStrings(conf.RawIndexHtml, replaceMap)
	UpdateIndex()
}

func UpdateIndex() {
	utils.Log.Debug("Updating index.html with settings...")
	favicon := setting.GetStr(conf.Favicon)
	logo := strings.Split(setting.GetStr(conf.Logo), "\n")[0]
	title := setting.GetStr(conf.SiteTitle)
	customizeHead := setting.GetStr(conf.CustomizeHead)
	customizeBody := setting.GetStr(conf.CustomizeBody)
	mainColor := setting.GetStr(conf.MainColor)
	utils.Log.Debug("Applying replacements for default pages...")
	replaceMap1 := map[string]string{
		"https://res.oplist.org/logo/logo.svg": favicon,
		"https://res.oplist.org/logo/logo.png": logo,
		"Loading...":                           title,
		"main_color: undefined":                fmt.Sprintf("main_color: '%s'", mainColor),
	}
	conf.ManageHtml = replaceStrings(conf.RawIndexHtml, replaceMap1)
	utils.Log.Debug("Applying replacements for manage pages...")
	replaceMap2 := map[string]string{
		"<!-- customize head -->": customizeHead + listColumnStyle + permanentDeleteScript,
		"<!-- customize body -->": customizeBody,
	}
	conf.IndexHtml = replaceStrings(conf.ManageHtml, replaceMap2)
	utils.Log.Debug("Index.html update completed")
}

func manifestIcon(src string) ManifestIcon {
	icon := ManifestIcon{Src: src, Sizes: "any"}
	u, err := url.Parse(src)
	if err != nil {
		return icon
	}
	mimeType := utils.GetMimeType(u.Path)
	if strings.HasPrefix(mimeType, "image/") {
		icon.Type = mimeType
	}
	return icon
}

func ManifestJSON(c *gin.Context) {
	// Get site configuration to ensure consistent base path handling
	siteConfig := getSiteConfig()

	// Get site title from settings
	siteTitle := setting.GetStr(conf.SiteTitle)

	// Get logo from settings, use the first line (light theme logo)
	logoSetting := setting.GetStr(conf.Logo)
	logoUrl := strings.Split(logoSetting, "\n")[0]

	// Use base path from site config for consistency
	basePath := siteConfig.BasePath

	// Determine scope and start_url
	// PWA scope and start_url should always point to our application's base path
	// regardless of whether static resources come from CDN or local server
	scope := basePath
	startURL := basePath

	manifest := Manifest{
		Display:  "standalone",
		Scope:    scope,
		StartURL: startURL,
		Name:     siteTitle,
		Icons:    []ManifestIcon{manifestIcon(logoUrl)},
	}

	c.Header("Content-Type", "application/json")
	c.Header("Cache-Control", "public, max-age=3600") // cache for 1 hour

	if err := json.NewEncoder(c.Writer).Encode(manifest); err != nil {
		utils.Log.Errorf("Failed to encode manifest.json: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to generate manifest"})
		return
	}
}

func Static(r *gin.RouterGroup, noRoute func(handlers ...gin.HandlerFunc)) {
	utils.Log.Debug("Setting up static routes...")
	siteConfig := getSiteConfig()
	initStatic()
	initIndex(siteConfig)
	folders := []string{"assets", "images", "streamer", "static"}

	if conf.Conf.Cdn == "" {
		utils.Log.Debug("Setting up static file serving...")
		r.Use(func(c *gin.Context) {
			for _, folder := range folders {
				if strings.HasPrefix(c.Request.RequestURI, fmt.Sprintf("/%s/", folder)) {
					c.Header("Cache-Control", "public, max-age=15552000")
				}
			}
		})
		for _, folder := range folders {
			sub, err := fs.Sub(static, folder)
			if err != nil {
				utils.Log.Fatalf("can't find folder: %s", folder)
			}
			utils.Log.Debugf("Setting up route for folder: %s", folder)
			r.StaticFS(fmt.Sprintf("/%s/", folder), http.FS(sub))
		}
	} else {
		// Ensure static file redirected to CDN
		for _, folder := range folders {
			r.GET(fmt.Sprintf("/%s/*filepath", folder), func(c *gin.Context) {
				filepath := c.Param("filepath")
				c.Redirect(http.StatusFound, fmt.Sprintf("%s/%s%s", siteConfig.Cdn, folder, filepath))
			})
		}
	}

	utils.Log.Debug("Setting up catch-all route...")
	noRoute(func(c *gin.Context) {
		if c.Request.Method != "GET" && c.Request.Method != "POST" {
			c.Status(405)
			return
		}
		c.Header("Content-Type", "text/html")
		c.Status(200)
		if strings.HasPrefix(c.Request.URL.Path, "/@manage") {
			_, _ = c.Writer.WriteString(conf.ManageHtml)
		} else {
			_, _ = c.Writer.WriteString(conf.IndexHtml)
		}
		c.Writer.Flush()
		c.Writer.WriteHeaderNow()
	})
}

// listColumnStyle widens the name column of the file list and pins the size
// and modified columns to fixed widths (upstream uses 50%/17%/33%, leaving a
// large gap between size and modified on wide screens). Injected into the
// index page only; the manage pages keep the upstream layout. Mobile widths
// are untouched (modified is hidden there).
const listColumnStyle = `<style>
@media (min-width: 768px) {
  .list-item .name-box, .list .title > *:nth-child(1) {
    width: calc(100% - 300px) !important;
    min-width: 0;
  }
  .list-item .size, .list-item .disk-usage-percentage, .list .title > *:nth-child(2) {
    width: 110px !important;
    flex: none;
  }
  .list-item .modified, .list .title > *:nth-child(3) {
    width: 190px !important;
    flex: none;
  }
}
</style>`

// permanentDeleteScript adds a default-checked "permanent delete" checkbox
// to the delete confirmation dialog (openlistplus). When checked, the
// confirm button calls /api/fs/permanent_remove instead of the normal
// recycle-bin delete; unchecked keeps the original behaviour.
const permanentDeleteScript = `<script>
(function(){
  var LABEL = "彻底删除（不经过回收站）";
  function selectedNames(){
    var names = [];
    document.querySelectorAll(".list-item.selected .name, .grid-item.selected .name").forEach(function(el){
      var n = (el.textContent || "").trim();
      if(n) names.push(n);
    });
    return names;
  }
  function enhance(dialog){
    if(dialog.dataset.olpPermanent) return;
    var text = dialog.textContent || "";
    if(text.indexOf("确定要删除所选对象吗") < 0 && text.indexOf("Are you sure to delete the selected object") < 0) return;
    dialog.dataset.olpPermanent = "1";
    var buttons = dialog.querySelectorAll("button");
    if(buttons.length < 2) return;
    var confirmBtn = buttons[buttons.length - 1];
    var cancelBtn = buttons[buttons.length - 2];
    var wrap = document.createElement("label");
    wrap.style.cssText = "display:flex;align-items:center;gap:6px;margin-top:10px;cursor:pointer;color:#e5484d;font-size:14px";
    var box = document.createElement("input");
    box.type = "checkbox";
    box.checked = true;
    wrap.appendChild(box);
    wrap.appendChild(document.createTextNode(LABEL));
    var seed = null;
    dialog.querySelectorAll("label").forEach(function(el){
      var lt = el.textContent || "";
      if(lt.indexOf("跟踪传输种子附属文件") >= 0 || lt.indexOf("Follow transfer seed") >= 0) seed = el;
    });
    if(seed && seed.parentElement){
      seed.parentElement.insertBefore(wrap, seed.nextSibling);
    } else {
      var footer = confirmBtn.parentElement;
      wrap.style.marginLeft = "24px";
      if(footer && footer.parentElement) footer.parentElement.insertBefore(wrap, footer);
      else dialog.appendChild(wrap);
    }
    confirmBtn.addEventListener("click", function(ev){
      if(!box.checked) return;
      ev.preventDefault();
      ev.stopImmediatePropagation();
      ev.stopPropagation();
      var names = selectedNames();
      if(!names.length){ alert("没有读到选中的文件，请取消勾选后用普通删除"); return; }
      var dir = decodeURIComponent(location.pathname);
      confirmBtn.disabled = true;
      fetch("/api/fs/permanent_remove", {
        method: "POST",
        headers: {"Content-Type": "application/json", "Authorization": localStorage.getItem("token") || ""},
        body: JSON.stringify({dir: dir, names: names})
      }).then(function(r){ return r.json(); }).then(function(res){
        confirmBtn.disabled = false;
        if(res && res.code === 200){
          cancelBtn.click();
          location.reload();
        } else {
          alert("彻底删除失败：" + ((res && res.message) || "未知错误") + "。可取消勾选后用普通删除。");
        }
      }).catch(function(e){
        confirmBtn.disabled = false;
        alert("彻底删除请求失败：" + e);
      });
    }, true);
  }
  // Copy/move dialog: opt-in no-disk streaming transfer (default off =
  // stock behaviour). The flag is injected into the fs/copy|move request.
  function enhanceCopyMove(dialog){
    if(dialog.dataset.olpStream) return;
    var text = dialog.textContent || "";
    if(text.indexOf("选择目标文件夹") < 0 && text.indexOf("Choose destination folder") < 0) return;
    var seed = null;
    dialog.querySelectorAll("label").forEach(function(el){
      var lt = el.textContent || "";
      if(lt.indexOf("跟踪传输种子附属文件") >= 0 || lt.indexOf("Follow transfer seed") >= 0) seed = el;
    });
    if(!seed || !seed.parentElement) return;
    dialog.dataset.olpStream = "1";
    var wrap = document.createElement("label");
    wrap.style.cssText = "display:flex;align-items:center;gap:6px;cursor:pointer;font-size:14px";
    var box = document.createElement("input");
    box.type = "checkbox";
    box.checked = false;
    box.addEventListener("change", function(){ window.__olpStream = box.checked; });
    wrap.appendChild(box);
    wrap.appendChild(document.createTextNode("不落盘流式传输（多连接）"));
    seed.parentElement.insertBefore(wrap, seed.nextSibling);
  }
  var origOpen = XMLHttpRequest.prototype.open;
  var origSend = XMLHttpRequest.prototype.send;
  XMLHttpRequest.prototype.open = function(method, url){
    this.__olpUrl = url;
    return origOpen.apply(this, arguments);
  };
  XMLHttpRequest.prototype.send = function(body){
    if(window.__olpStream && typeof body === "string" && this.__olpUrl &&
       (this.__olpUrl.indexOf("/api/fs/copy") >= 0 || this.__olpUrl.indexOf("/api/fs/move") >= 0)){
      try {
        var obj = JSON.parse(body);
        obj.stream = true;
        body = JSON.stringify(obj);
      } catch(e) {}
      window.__olpStream = false;
    }
    return origSend.call(this, body);
  };
  var obs = new MutationObserver(function(){
    document.querySelectorAll("[role=dialog], .hope-modal__content, section").forEach(function(d){
      enhance(d);
      enhanceCopyMove(d);
    });
  });
  obs.observe(document.documentElement, {childList: true, subtree: true});
})();
</script>`
