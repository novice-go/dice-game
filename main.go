package main

import (
	"embed"
	"math/rand"
	"net/http"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

// ─── 游戏逻辑 ────────────────────────────────────────────────────────────────

var rng = rand.New(rand.NewSource(time.Now().UnixNano()))
var rngMu sync.Mutex

func rollDice() (int, int, int) {
	rngMu.Lock()
	defer rngMu.Unlock()
	return rng.Intn(6) + 1, rng.Intn(6) + 1, rng.Intn(6) + 1
}

func isTriple(d1, d2, d3 int) bool { return d1 == d2 && d2 == d3 }
func isBig(d1, d2, d3 int) bool    { return d1+d2+d3 >= 11 }

func numberCount(num, d1, d2, d3 int) int {
	c := 0
	for _, d := range []int{d1, d2, d3} {
		if d == num {
			c++
		}
	}
	return c
}

// ─── Session 存储（内存） ────────────────────────────────────────────────────

type Session struct {
	Name    string `json:"name"`
	Balance int    `json:"balance"`
}

var (
	sessions   = map[string]*Session{}
	sessionsMu sync.Mutex
)

func getSession(id string) *Session {
	sessionsMu.Lock()
	defer sessionsMu.Unlock()
	return sessions[id]
}

func setSession(id string, s *Session) {
	sessionsMu.Lock()
	defer sessionsMu.Unlock()
	sessions[id] = s
}

// ─── 静态页面（内嵌） ────────────────────────────────────────────────────────

//go:embed static
var staticFiles embed.FS

// ─── API 数据结构 ─────────────────────────────────────────────────────────────

type BetItem struct {
	Type   string `json:"type"`   // "big" | "small" | "number"
	Number int    `json:"number"` // 仅 type=="number" 有效
	Amount int    `json:"amount"`
}

type RollRequest struct {
	SessionID string    `json:"session_id"`
	Bets      []BetItem `json:"bets"`
}

type BetResult struct {
	Type   string `json:"type"`
	Number int    `json:"number"`
	Amount int    `json:"amount"`
	Win    bool   `json:"win"`
	Back   int    `json:"back"` // 实际返还金额（含本金）
	Msg    string `json:"msg"`
}

type RollResponse struct {
	D1        int         `json:"d1"`
	D2        int         `json:"d2"`
	D3        int         `json:"d3"`
	Total     int         `json:"total"`
	IsTriple  bool        `json:"is_triple"`
	IsBig     bool        `json:"is_big"`
	Results   []BetResult `json:"results"`
	NetChange int         `json:"net_change"`
	Balance   int         `json:"balance"`
}

// ─── main ────────────────────────────────────────────────────────────────────

func main() {
	gin.SetMode(gin.ReleaseMode)
	r := gin.Default()

	// 静态文件
	r.GET("/", func(c *gin.Context) {
		data, _ := staticFiles.ReadFile("static/index.html")
		c.Data(http.StatusOK, "text/html; charset=utf-8", data)
	})

	// 创建 / 获取玩家
	r.POST("/api/player", func(c *gin.Context) {
		var req struct {
			Name string `json:"name"`
		}
		if err := c.ShouldBindJSON(&req); err != nil || req.Name == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "请输入名字"})
			return
		}
		id := req.Name // 简单用名字做 session id
		s := getSession(id)
		if s == nil {
			s = &Session{Name: req.Name, Balance: 10000}
			setSession(id, s)
		}
		c.JSON(http.StatusOK, gin.H{"session_id": id, "name": s.Name, "balance": s.Balance})
	})

	// 掷骰子 + 结算
	r.POST("/api/roll", func(c *gin.Context) {
		var req RollRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "参数错误"})
			return
		}
		s := getSession(req.SessionID)
		if s == nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "请先创建玩家"})
			return
		}
		if len(req.Bets) == 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "至少下一注"})
			return
		}

		// 校验余额 & 扣本金
		totalBet := 0
		for _, b := range req.Bets {
			if b.Amount <= 0 {
				c.JSON(http.StatusBadRequest, gin.H{"error": "下注金额必须大于0"})
				return
			}
			totalBet += b.Amount
		}
		if totalBet > s.Balance {
			c.JSON(http.StatusBadRequest, gin.H{"error": "余额不足"})
			return
		}
		s.Balance -= totalBet

		// 掷骰子
		d1, d2, d3 := rollDice()
		triple := isTriple(d1, d2, d3)
		big := isBig(d1, d2, d3)

		// 结算每注
		var results []BetResult
		totalBack := 0
		for _, b := range req.Bets {
			res := BetResult{Type: b.Type, Number: b.Number, Amount: b.Amount}
			switch b.Type {
			case "number":
				cnt := numberCount(b.Number, d1, d2, d3)
				if cnt == 0 {
					res.Win = false
					res.Back = 0
					res.Msg = "未出现，损失本金"
				} else {
					res.Win = true
					res.Back = b.Amount + b.Amount*cnt
					res.Msg = ""
				}
			case "big":
				if triple || !big {
					res.Win = false
					res.Back = 0
					if triple {
						res.Msg = "豹子，买大输"
					} else {
						res.Msg = "开小，买大输"
					}
				} else {
					res.Win = true
					res.Back = b.Amount * 2
					res.Msg = "开大，赢！"
				}
			case "small":
				if triple || big {
					res.Win = false
					res.Back = 0
					if triple {
						res.Msg = "豹子，买小输"
					} else {
						res.Msg = "开大，买小输"
					}
				} else {
					res.Win = true
					res.Back = b.Amount * 2
					res.Msg = "开小，赢！"
				}
			}
			totalBack += res.Back
			results = append(results, res)
		}

		s.Balance += totalBack
		netChange := totalBack - totalBet

		c.JSON(http.StatusOK, RollResponse{
			D1: d1, D2: d2, D3: d3,
			Total:     d1 + d2 + d3,
			IsTriple:  triple,
			IsBig:     big,
			Results:   results,
			NetChange: netChange,
			Balance:   s.Balance,
		})
	})

	if err := r.Run(":8080"); err != nil {
		panic(err)
	}
}
