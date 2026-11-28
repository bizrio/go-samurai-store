package handler

import (
	"database/sql"
	"log"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/bizrio/go-samurai-store/backend/internal/database"
)

// --- 1. 型定義（struct） ---

// お気に入り追加リクエストのボディを表す構造体
type FavoriteRequest struct {
	ProductID int `json:"productId" binding:"required"`
}

// --- 2. ヘルパー関数 ---

// HTTPリクエストのコンテキストからログインユーザーIDを取得する関数
// 取得できなかった場合はエラーレスポンスを返し、第2戻り値にfalseを返す
func getLoginUserID(c *gin.Context, handlerName string) (int, bool) {
	// HTTPリクエストのコンテキストからユーザー情報を取得する
	// （ミドルウェア関数AuthMiddlewareが実行されていることが前提）
	userClaims, exists := c.Get("user")
	if !exists {
		log.Printf("%s: ユーザー情報がコンテキストにありません", handlerName)
		c.JSON(http.StatusUnauthorized, gin.H{"error": "ログインが必要です"})
		return 0, false
	}

	// 型アサーションでクレームを取得する
	claims, ok := userClaims.(*JWTCustomClaims) // auth.goファイルで定義した型
	if !ok {
		log.Printf("%s: ユーザー情報の型アサーションに失敗しました", handlerName)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "サーバーエラーが発生しました"})
		return 0, false
	}

	return claims.UserID, true
}

// パスパラメータ（:id）から商品IDを取得する関数
// 取得できなかった場合はエラーレスポンスを返し、第2戻り値にfalseを返す
func getProductIDFromParam(c *gin.Context, handlerName string) (int, bool) {
	productIDStr := c.Param("id")
	productID, err := strconv.Atoi(productIDStr)
	if err != nil || productID < 1 {
		log.Printf("%s: 不正な商品ID形式です: %v", handlerName, err)
		c.JSON(http.StatusBadRequest, gin.H{"error": "商品IDが不正です"})
		return 0, false
	}
	return productID, true
}

// --- 3. ハンドラ定義 ---

// お気に入り商品一覧を返す関数（GET /api/favorites）
func ListFavoritesHandler(c *gin.Context) {
	// コンテキストからログインユーザーIDを取得する
	userID, ok := getLoginUserID(c, "ListFavoritesHandler")
	if !ok {
		return
	}

	// データベース接続を取得する
	db := database.GetDB()

	// お気に入り（favorites）と商品（products）を結合して商品情報を取得するSQL文を準備する
	// レビューの平均評価とレビュー数も合わせて取得する
	query := `
		SELECT
			p.id,
			p.name,
			p.price,
			p.stock,
			p.image_url,
			p.updated_at,
			COALESCE(ROUND(AVG(r.score), 1), 0.0) AS review_avg,
			COALESCE(COUNT(r.id), 0) AS review_count
		FROM favorites AS f
		INNER JOIN products AS p ON f.product_id = p.id
		LEFT JOIN reviews AS r ON p.id = r.product_id
		WHERE f.user_id = ?
		GROUP BY p.id, p.name, p.price, p.stock, p.image_url, p.updated_at, f.created_at
		ORDER BY f.created_at DESC
	`

	// SQL文を実行する
	rows, err := db.Query(query, userID)
	if err != nil {
		log.Printf("お気に入り一覧の取得エラー (UserID=%d): %v", userID, err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "サーバーエラーが発生しました"})
		return
	}
	defer rows.Close()

	// 商品データを格納するスライス
	favorites := []ProductListItem{} // product.goファイルで定義した型

	// SQL文の実行結果をスキャンする
	for rows.Next() {
		var p ProductListItem
		// image_urlカラムがNULLの場合に対応するため、sql.NullString型の変数imageUrlを用意する
		var imageUrl sql.NullString
		if err := rows.Scan(
			&p.ID,
			&p.Name,
			&p.Price,
			&p.Stock,
			&imageUrl,
			&p.UpdatedAt,
			&p.ReviewAvg,
			&p.ReviewCount,
		); err != nil {
			log.Printf("お気に入り商品データのスキャンエラー (UserID=%d): %v", userID, err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "サーバーエラーが発生しました"})
			return
		}
		// 変数imageUrlがNULLでない場合にのみ、ProductListItem構造体のImageURLフィールドに値をセットする
		if imageUrl.Valid {
			p.ImageURL = &imageUrl.String
		}
		favorites = append(favorites, p)
	}
	if err := rows.Err(); err != nil {
		log.Printf("お気に入り一覧データ取得中の行エラー (UserID=%d): %v", userID, err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "サーバーエラーが発生しました"})
		return
	}

	// JSONとしてレスポンスを返す
	c.JSON(http.StatusOK, favorites)
}

// 商品をお気に入りに追加する関数（POST /api/favorites）
func AddFavoriteHandler(c *gin.Context) {
	// コンテキストからログインユーザーIDを取得する
	userID, ok := getLoginUserID(c, "AddFavoriteHandler")
	if !ok {
		return
	}

	// HTTPリクエストボディをFavoriteRequest構造体にバインドする
	var req FavoriteRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		log.Printf("お気に入り追加リクエストのバインドエラー: %v", err)
		c.JSON(http.StatusBadRequest, gin.H{"error": "商品IDが不正です"})
		return
	}

	// データベース接続を取得する
	db := database.GetDB()

	// お気に入りを登録するSQL文を実行する
	// favoritesテーブルには(user_id, product_id)のUNIQUE制約があるため、
	// 同じ商品が登録済みの場合はON DUPLICATE KEY UPDATEで何もせず、エラーにしない
	query := `
		INSERT INTO favorites (user_id, product_id)
		VALUES (?, ?)
		ON DUPLICATE KEY UPDATE id = id
	`
	_, err := db.Exec(query, userID, req.ProductID)
	if err != nil {
		log.Printf("お気に入り登録エラー (UserID=%d, ProductID=%d): %v", userID, req.ProductID, err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "お気に入りの登録に失敗しました"})
		return
	}

	// 登録成功のレスポンスを返す
	c.JSON(http.StatusCreated, gin.H{"message": "お気に入りに追加しました"})
}

// 特定の商品がお気に入りに登録済みかどうかを返す関数（GET /api/favorites/:id）
func GetFavoriteStatusHandler(c *gin.Context) {
	// コンテキストからログインユーザーIDを取得する
	userID, ok := getLoginUserID(c, "GetFavoriteStatusHandler")
	if !ok {
		return
	}

	// パスパラメータ（:id）から「商品ID」を取得する
	productID, ok := getProductIDFromParam(c, "GetFavoriteStatusHandler")
	if !ok {
		return
	}

	// データベース接続を取得する
	db := database.GetDB()

	// 該当データが存在するかどうかを確認するSQL文を実行する
	query := `
		SELECT EXISTS(
			SELECT 1 FROM favorites WHERE user_id = ? AND product_id = ?
		)
	`
	var isFavorite bool
	err := db.QueryRow(query, userID, productID).Scan(&isFavorite)
	if err != nil {
		log.Printf("お気に入り状態の取得エラー (UserID=%d, ProductID=%d): %v", userID, productID, err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "サーバーエラーが発生しました"})
		return
	}

	// JSONとしてレスポンスを返す
	c.JSON(http.StatusOK, gin.H{"isFavorite": isFavorite})
}

// 商品をお気に入りから削除する関数（DELETE /api/favorites/:id）
func RemoveFavoriteHandler(c *gin.Context) {
	// コンテキストからログインユーザーIDを取得する
	userID, ok := getLoginUserID(c, "RemoveFavoriteHandler")
	if !ok {
		return
	}

	// パスパラメータ（:id）から「商品ID」を取得する
	productID, ok := getProductIDFromParam(c, "RemoveFavoriteHandler")
	if !ok {
		return
	}

	// データベース接続を取得する
	db := database.GetDB()

	// お気に入りを削除するSQL文を実行する
	query := `
		DELETE FROM favorites
		WHERE user_id = ? AND product_id = ?
	`
	result, err := db.Exec(query, userID, productID)
	if err != nil {
		log.Printf("お気に入り削除エラー (UserID=%d, ProductID=%d): %v", userID, productID, err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "お気に入りの削除に失敗しました"})
		return
	}

	// 削除対象が存在しなかった場合は404 Not Foundを返す
	rowsAffected, err := result.RowsAffected()
	if err != nil {
		log.Printf("お気に入り削除件数の取得エラー (UserID=%d, ProductID=%d): %v", userID, productID, err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "サーバーエラーが発生しました"})
		return
	}
	if rowsAffected == 0 {
		log.Printf("お気に入り削除対象なし (UserID=%d, ProductID=%d)", userID, productID)
		c.JSON(http.StatusNotFound, gin.H{"error": "お気に入りに登録されていません"})
		return
	}

	// 削除成功のレスポンスを返す
	c.JSON(http.StatusOK, gin.H{"message": "お気に入りから削除しました"})
}
